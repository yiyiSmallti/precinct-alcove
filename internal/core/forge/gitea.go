package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gitea reads one repository's pull requests over Gitea's REST API, as
// the member: with the git credential they push to that host with.
type gitea struct {
	token       string
	api         string // base + "/api/v1"
	owner, name string
	user, pass  string // "" reads anonymously
	host        string
}

// isGitea remembers, per web base, whether /api/v1/version answered as
// Gitea; a failed request is not remembered.
var (
	giteaMu    sync.Mutex
	giteaBases = map[string]giteaProbe{}
)

type giteaProbe struct {
	is  bool
	at  time.Time
	api string // where /version answered, once redirects were followed
}

const probeTTL = 10 * time.Minute

var httpClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// giteaFor is the Gitea client of r, nil when r's host is not Gitea.
func giteaFor(ctx context.Context, dir string, r remote) (*gitea, error) {
	g := &gitea{api: r.base + "/api/v1", owner: r.owner, name: r.name, host: r.host}
	g.user, g.pass = credential(ctx, dir, r)
	giteaMu.Lock()
	p, ok := giteaBases[r.base]
	giteaMu.Unlock()
	if !ok || time.Since(p.at) > probeTTL {
		is, err := g.probe(ctx)
		if err != nil {
			return nil, err
		}
		p = giteaProbe{is: is, at: time.Now(), api: g.api}
		giteaMu.Lock()
		giteaBases[r.base] = p
		giteaMu.Unlock()
	}
	if !p.is {
		return nil, nil
	}
	g.api = p.api
	return g, nil
}

// probe asks /version: Gitea and Forgejo answer {"version": "..."}. A server
// that sends the origin's address on to another of its own (http to https)
// is spoken to there from then on: a write is never sent through a redirect.
func (g *gitea) probe(ctx context.Context) (bool, error) {
	req, err := g.request(ctx, "/version")
	if err != nil {
		return false, err
	}
	resp, err := following(g.trusts).Do(req)
	if err != nil {
		return false, fmt.Errorf("连不上 %s：%w", g.host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	var v struct {
		Version string `json:"version"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v) != nil || v.Version == "" {
		return false, nil
	}
	if final := resp.Request.URL; g.trusts(final) && final.RawQuery == "" {
		if api, ok := strings.CutSuffix(final.String(), "/version"); ok {
			g.api = api
		}
	}
	return true, nil
}

// credential is what git's credential helpers hold for r's host: the
// member's own, the one they push with. Never a prompt: none is "".
func credential(ctx context.Context, dir string, r remote) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "credential", "fill")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GCM_INTERACTIVE=never")
	in := fmt.Sprintf("protocol=%s\nhost=%s\npath=%s\n", r.scheme, r.host, r.path)
	if r.user != "" {
		in += "username=" + r.user + "\n"
	}
	cmd.Stdin = strings.NewReader(in + "\n")
	out, err := cmd.Output()
	if err != nil {
		return "", ""
	}
	var user, pass string
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(l, "=")
		switch k {
		case "username":
			user = v
		case "password":
			pass = v
		}
	}
	if pass == "" {
		return "", ""
	}
	return user, pass
}

func (g *gitea) request(ctx context.Context, path string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.api+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if g.token != "" {
		req.Header.Set("Authorization", "token "+g.token)
	} else if g.pass != "" {
		req.SetBasicAuth(g.user, g.pass)
	}
	return req, nil
}

func (g *gitea) get(ctx context.Context, path string, v any) error {
	req, err := g.request(ctx, path)
	if err != nil {
		return err
	}
	resp, err := following(g.trusts).Do(req)
	if err != nil {
		return fmt.Errorf("连不上 %s：%w", g.host, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(body, &e)
		msg := strings.TrimSpace(e.Message)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		if g.pass == "" && g.token == "" && (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404) {
			return &statusError{status: resp.StatusCode, text: fmt.Sprintf("git 里没有 %s 的凭据，读不到 %s/%s 的 PR（Gitea %d：%s）", g.host, g.owner, g.name, resp.StatusCode, msg)}
		}
		return &statusError{status: resp.StatusCode, text: fmt.Sprintf("Gitea %s 答 %d：%s", path, resp.StatusCode, msg)}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("Gitea %s 答的不是 JSON：%w", path, err)
	}
	return nil
}

func (g *gitea) repoPath() string {
	return "/repos/" + url.PathEscape(g.owner) + "/" + url.PathEscape(g.name)
}

type giteaPull struct {
	Body      string
	Requested []giteaUser `json:"requested_reviewers"`
	Number    int         `json:"number"`
	Title     string      `json:"title"`
	HTMLURL   string      `json:"html_url"`
	State     string      `json:"state"`
	Draft     bool        `json:"draft"`
	Merged    bool        `json:"merged"`
	Mergeable bool        `json:"mergeable"`
	MergedAt  string      `json:"merged_at"`
	ClosedAt  string      `json:"closed_at"`
	Head      struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type giteaUser struct {
	Login string `json:"login"`
}

// lookup reads the pull request numbered in known, or else the one whose
// head is branch in the repository from (owner/name): an open one before
// closed ones.
func (g *gitea) lookup(ctx context.Context, branch, known, from string) (*PR, error) {
	var p giteaPull
	if known != "" {
		n := NumberOf(known)
		if n == 0 {
			return nil, fmt.Errorf("%s 不是 PR 的链接", known)
		}
		if err := g.get(ctx, g.repoPath()+"/pulls/"+strconv.Itoa(n), &p); err != nil {
			return nil, err
		}
	} else {
		// Open ones first, every page: an open pull request behind many
		// more recently updated ones is still the branch's, ahead of a
		// closed one of the same branch.
		var found bool
		var err error
		if p, found, err = g.find(ctx, "open", branch, from); err == nil && !found {
			p, found, err = g.find(ctx, "closed", branch, from)
		}
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, nil
		}
	}
	out := &PR{Forge: "gitea", URL: p.HTMLURL, Number: p.Number, Title: p.Title, Branch: p.Head.Ref, Base: p.Base.Ref, Head: p.Head.SHA,
		MergedAt: parseTime(p.MergedAt), ClosedAt: parseTime(p.ClosedAt), Checks: []Check{}, Comments: []Comment{}}
	switch {
	case p.Merged:
		out.State = "merged"
	case p.State == "closed":
		out.State = "closed"
	default:
		out.State = "open"
		out.Mergeable = "conflicting"
		if p.Mergeable {
			out.Mergeable = "mergeable"
		}
	}
	out.Body = p.Body
	for _, u := range p.Requested {
		out.review(Person{ID: u.Login, Name: u.Login})
	}
	out.Draft = p.Draft || wip(p.Title)
	if p.Head.SHA != "" {
		var st struct {
			Statuses []struct {
				Context   string `json:"context"`
				Status    string `json:"status"`
				TargetURL string `json:"target_url"`
			} `json:"statuses"`
		}
		if err := g.get(ctx, g.repoPath()+"/commits/"+url.PathEscape(p.Head.SHA)+"/status?limit=50", &st); err != nil {
			return nil, err
		}
		for _, s := range st.Statuses {
			ck := Check{Name: s.Context, State: giteaCheck(s.Status), URL: absolute(p.HTMLURL, s.TargetURL)}
			if m := giteaJob.FindStringSubmatch(ck.URL); m != nil && strings.EqualFold(m[1], g.owner+"/"+g.name) {
				ck.Run, ck.Job = m[2], m[3]
			}
			out.Checks = append(out.Checks, ck)
		}
	}
	var comments []struct {
		ID        int64     `json:"id"`
		Body      string    `json:"body"`
		User      giteaUser `json:"user"`
		CreatedAt string    `json:"created_at"`
	}
	if err := g.get(ctx, fmt.Sprintf("%s/issues/%d/comments", g.repoPath(), p.Number), &comments); err != nil {
		return nil, err
	}
	for _, c := range comments {
		if strings.TrimSpace(c.Body) != "" {
			out.Comments = append(out.Comments, Comment{ID: "c" + strconv.FormatInt(c.ID, 10), Author: c.User.Login, Body: c.Body, At: parseTime(c.CreatedAt)})
		}
	}
	type review struct {
		ID            int64     `json:"id"`
		State         string    `json:"state"`
		Body          string    `json:"body"`
		User          giteaUser `json:"user"`
		SubmittedAt   string    `json:"submitted_at"`
		CommentsCount int       `json:"comments_count"`
		Dismissed     bool      `json:"dismissed"`
	}
	// Every page, oldest first: the verdict is each reviewer's latest. A
	// page shorter than asked for may only be the server's own cap, so
	// reading stops at an empty one.
	var reviews []review
	for page := 1; ; page++ {
		var batch []review
		if err := g.get(ctx, fmt.Sprintf("%s/pulls/%d/reviews?limit=50&page=%d", g.repoPath(), p.Number, page), &batch); err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		reviews = append(reviews, batch...)
		if page == 100 {
			return nil, fmt.Errorf("Gitea 上 %s/%s#%d 的评审超过 100 页", g.owner, g.name, p.Number)
		}
	}
	latest := map[string]string{} // each reviewer's latest verdict
	// A discussion is the comments on one line, whichever review each came
	// with; its first one says whether it is resolved.
	type discussion struct {
		review, comment int64
		resolved        bool
	}
	discussions := map[string]discussion{}
	for _, r := range reviews {
		verdict := ""
		switch r.State {
		case "APPROVED":
			verdict = "approved"
		case "REQUEST_CHANGES":
			verdict = "changes_requested"
		case "COMMENT":
		default:
			continue // PENDING (unsubmitted), REQUEST_REVIEW
		}
		if verdict != "" && !r.Dismissed {
			latest[r.User.Login] = verdict
		}
		if strings.TrimSpace(r.Body) != "" || verdict != "" {
			out.Comments = append(out.Comments, Comment{ID: "r" + strconv.FormatInt(r.ID, 10), Author: r.User.Login, Body: r.Body, Review: verdict, At: parseTime(r.SubmittedAt)})
		}
		if r.CommentsCount == 0 {
			continue
		}
		var lines []struct {
			ID               int64     `json:"id"`
			Body             string    `json:"body"`
			User             giteaUser `json:"user"`
			Path             string    `json:"path"`
			Position         int       `json:"position"`
			OriginalPosition int       `json:"original_position"`
			CreatedAt        string    `json:"created_at"`
			Resolver         *giteaUser
		}
		if err := g.get(ctx, fmt.Sprintf("%s/pulls/%d/reviews/%d/comments", g.repoPath(), p.Number, r.ID), &lines); err != nil {
			return nil, err
		}
		for _, l := range lines {
			if strings.TrimSpace(l.Body) == "" {
				continue
			}
			path, line := l.Path, l.Position
			if line == 0 {
				line = l.OriginalPosition
			}
			if path != "" && line > 0 {
				path = fmt.Sprintf("%s:%d", path, line)
			}
			key := fmt.Sprint(l.Path, "\x00", l.Position, "\x00", l.OriginalPosition)
			d, ok := discussions[key]
			if !ok {
				d = discussion{r.ID, l.ID, l.Resolver != nil}
				discussions[key] = d
			}
			out.Comments = append(out.Comments, Comment{ID: "rc" + strconv.FormatInt(l.ID, 10), Author: l.User.Login, Body: l.Body, Path: path, At: parseTime(l.CreatedAt),
				Thread: strconv.FormatInt(d.review, 10), Root: strconv.FormatInt(d.comment, 10), Resolvable: true, Resolved: d.resolved})
		}
	}
	for _, v := range latest {
		if v == "changes_requested" {
			out.Review = v
			break
		}
		out.Review = v
	}
	sortComments(out.Comments)
	return out, nil
}

// find is the most recently updated pull request in state whose head is
// branch of the repository from, reading page after page to an empty one.
func (g *gitea) find(ctx context.Context, state, branch, from string) (giteaPull, bool, error) {
	own := strings.EqualFold(from, g.owner+"/"+g.name)
	for page := 1; page <= 100; page++ {
		var list []giteaPull
		if err := g.get(ctx, fmt.Sprintf("%s/pulls?state=%s&sort=recentupdate&limit=50&page=%d", g.repoPath(), state, page), &list); err != nil {
			return giteaPull{}, false, err
		}
		if len(list) == 0 {
			return giteaPull{}, false, nil
		}
		for _, x := range list {
			if x.Head.Ref == branch && (x.Head.Repo == nil && own || x.Head.Repo != nil && strings.EqualFold(x.Head.Repo.FullName, from)) {
				return x, true, nil
			}
		}
	}
	return giteaPull{}, false, fmt.Errorf("Gitea 上 %s/%s 的 PR 超过 100 页，没找到分支 %s 的", g.owner, g.name, branch)
}

// giteaCheck maps a commit status (pending, success, error, failure,
// warning) onto Check.State.
func giteaCheck(s string) string {
	switch s {
	case "success", "warning":
		return "success"
	case "error", "failure":
		return "failure"
	}
	return "pending"
}

// wip reports a title Gitea counts as work in progress (its default
// WORK_IN_PROGRESS_PREFIXES).
func wip(title string) bool {
	t := strings.ToUpper(title)
	return strings.HasPrefix(t, "WIP:") || strings.HasPrefix(t, "[WIP]")
}

func sortComments(cs []Comment) {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].At.Before(cs[j].At) })
}

var errNoCLI = errors.New("没找到 GitHub CLI（gh），读不到 GitHub 上的 PR")
