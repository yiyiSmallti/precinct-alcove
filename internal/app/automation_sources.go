package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type ghQuery func(context.Context, ...string) ([]byte, error)

// Use the same credentials and CLI as the session PR panel. Launch hooks
// are resolved once for a poll, even when it takes several API calls.
func (a *App) autoGitHub(ctx context.Context, ws string, p *autoPoll) ghQuery {
	bin, dir, env := a.autoGH(ctx, ws)
	if bin == "" {
		return func(context.Context, ...string) ([]byte, error) {
			return nil, errors.New("未找到 GitHub CLI，请安装 gh")
		}
	}
	if p == nil {
		p = (&autoWatch{}).begin(a.now())
	}
	return p.watchGitHub(func(ctx context.Context, args ...string) (string, error) {
		return runGH(ctx, bin, dir, env, args...)
	})
}

// autoGH is the GitHub CLI for a workspace, and the folder and environment it
// runs in.
func (a *App) autoGH(ctx context.Context, ws string) (bin, dir string, env []string) {
	if w, err := a.autoFolder(ws); err == nil {
		dir = w.Dir
		bin, env = a.delivery.githubCLI(ctx, w, &worktree.Info{})
	}
	if bin == "" {
		bin = userGH(ctx)
	}
	return bin, dir, env
}

// ownedGitHubEvents marks the events of the account gh is signed in to. A
// run works as that account, so its own comment or review would start the
// next run, and that one another. Without knowing whose account it is, no
// event is taken.
func ownedGitHubEvents(ctx context.Context, r localRule, gh ghQuery) ([]autoEvent, error) {
	if r.Event == "github.tag" || r.Event == "github.ci_failed" || r.Event == "github.pr_merged" {
		// How the repository stands, whoever pushed. A PR is merged once,
		// so a run that merges cannot start itself again.
		return githubEvents(ctx, r, gh)
	}
	list, err := githubEvents(ctx, r, gh)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	raw, err := gh(ctx, "api", "user")
	if err != nil {
		return nil, err
	}
	var me struct{ Login string }
	if json.Unmarshal(raw, &me) != nil || me.Login == "" {
		return nil, errors.New("无法确认 GitHub 当前账号，已停止读取事件")
	}
	for i := range list {
		list[i].Self = strings.EqualFold(list[i].Actor, me.Login)
	}
	return list, nil
}

type githubItem struct {
	ID                                   int64
	Number                               int
	Title, Body, Name, State, Conclusion string
	HTML                                 string     `json:"html_url"`
	Issue                                string     `json:"issue_url"`
	Pull                                 string     `json:"pull_request_url"`
	Created                              time.Time  `json:"created_at"`
	Merged                               *time.Time `json:"merged_at"`
	Updated                              time.Time  `json:"updated_at"`
	User, Actor                          struct{ Login string }
	PullRequest                          json.RawMessage        `json:"pull_request"`
	PullRequests                         []struct{ Number int } `json:"pull_requests"`
	Commit                               struct{ SHA string }
	Attempt                              int `json:"run_attempt"`
}

func githubEvents(ctx context.Context, r localRule, gh ghQuery) ([]autoEvent, error) {
	if r.Event == "github.review" || r.Event == "github.watch" {
		return prEvents(ctx, r, gh)
	}
	endpoints := map[string][]string{
		"github.pr_opened":    {"pulls?state=all&sort=created&direction=desc&per_page=100"},
		"github.pr_merged":    {"pulls?state=closed&sort=updated&direction=desc&per_page=100"},
		"github.issue_opened": {"issues?state=all&sort=created&direction=desc&per_page=100"},
		"github.comment":      {"issues/comments?sort=created&direction=desc&per_page=100", "pulls/comments?sort=created&direction=desc&per_page=100"},
		"github.tag":          {"tags?per_page=100"},
		"github.ci_failed":    {"actions/runs?status=failure&per_page=100"},
	}
	var out []autoEvent
	for _, ep := range endpoints[r.Event] {
		args := []string{"api", "repos/" + r.Place + "/" + ep}
		if r.Event == "github.tag" {
			args = append(args, "--paginate") // listed by name: a new one may be on any page
		}
		data, err := gh(ctx, args...)
		if errors.Is(err, errUnchanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var list []githubItem
		if r.Event == "github.ci_failed" {
			var res struct {
				Runs []githubItem `json:"workflow_runs"`
			}
			err = json.Unmarshal(data, &res)
			list = res.Runs
		} else {
			// Every page is an array of its own.
			for dec := json.NewDecoder(bytes.NewReader(data)); err == nil; {
				var page []githubItem
				err = dec.Decode(&page)
				list = append(list, page...)
			}
			if err == io.EOF {
				err = nil
			}
		}
		if err != nil {
			return nil, errors.New("无法读取 GitHub 事件")
		}
		for _, x := range list {
			e := autoEvent{Key: ep + fmt.Sprint(x.ID), Version: "1", Actor: x.User.Login, Subject: strconv.Itoa(x.Number), Text: strings.TrimSpace(x.Title + " " + x.Body), URL: x.HTML, At: x.Created}
			switch r.Event {
			case "github.issue_opened":
				if len(x.PullRequest) > 0 {
					continue
				}
			case "github.pr_merged":
				if x.Merged == nil {
					continue // closed without merging
				}
				e.Key, e.At, e.Text = "merged"+fmt.Sprint(x.ID), *x.Merged, strings.TrimSpace("已合并 "+x.Title+" "+x.Body)
			case "github.tag":
				e.Key, e.Version, e.Subject, e.Text = x.Name, x.Commit.SHA, x.Name, x.Name+" "+x.Commit.SHA
			case "github.comment":
				e.Subject = path.Base(x.Issue + x.Pull)
			case "github.ci_failed":
				if x.Conclusion != "failure" {
					continue
				}
				e.Actor, e.Text, e.At, e.Version = x.Actor.Login, x.Name+" 失败", x.Updated, strconv.Itoa(x.Attempt)
				for _, p := range x.PullRequests {
					e.Subject = strconv.Itoa(p.Number)
					if r.Subject == e.Subject {
						break
					}
				}
			}
			out = append(out, e)
		}
	}
	return out, nil
}

type prActivity struct {
	Number                int
	URL, State, Mergeable string
	Reviews, Comments     []struct {
		ID, Body, State        string
		Author                 struct{ Login string }
		CreatedAt, SubmittedAt time.Time
	}
	StatusCheckRollup []struct{ Name, Status, Conclusion, State, Context, DetailsURL, CompletedAt string }
}

// states is where the PR stands: its merge state, and its checks, which are
// news only once every one of them has finished. The states in between are
// remembered, so a conflict or a result that comes again is new again.
func (pr prActivity) states() []autoEvent {
	n := strconv.Itoa(pr.Number)
	var out []autoEvent
	ended, conflict := pr.State == "MERGED" || pr.State == "CLOSED", pr.Mergeable == "CONFLICTING"
	switch {
	case ended:
		out = append(out, autoEvent{Key: "status", Version: pr.State, Subject: n, Text: pr.State, URL: pr.URL})
	case pr.Mergeable != "" && pr.Mergeable != "UNKNOWN": // GitHub is still working that out
		out = append(out, autoEvent{Key: "status", Version: pr.State + pr.Mergeable, Subject: n, Text: pr.State + " " + pr.Mergeable, URL: pr.URL, Quiet: !conflict})
	}
	if len(pr.StatusCheckRollup) == 0 {
		return out
	}
	checks := autoEvent{Key: "checks", Subject: n, URL: pr.URL}
	var results, words []string
	for _, ch := range pr.StatusCheckRollup {
		if ch.Status != "COMPLETED" && (ch.State == "" || ch.State == "PENDING" || ch.State == "EXPECTED") {
			checks.Version, checks.Quiet = "pending", true
			return append(out, checks)
		}
		results = append(results, ch.Name+ch.Context+ch.DetailsURL+" "+ch.Conclusion+ch.State+ch.CompletedAt)
		words = append(words, ch.Name+ch.Context+" "+ch.Conclusion+ch.State)
		if at, err := time.Parse(time.RFC3339, ch.CompletedAt); err == nil && at.After(checks.When) {
			checks.When = at
		}
	}
	slices.Sort(results)
	checks.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(results, "\n"))))
	checks.Text = "CI 全部结束：" + strings.Join(words, "，")
	return append(out, checks)
}

func prEvents(ctx context.Context, r localRule, gh ghQuery) ([]autoEvent, error) {
	fields := "number,url,reviews"
	if r.Event == "github.watch" {
		fields += ",comments,state,mergeable,statusCheckRollup"
	}
	var list []prActivity
	if r.Subject == "" {
		raw, err := gh(ctx, "pr", "list", "-R", r.Place, "--state", "all", "--limit", "50", "--search", "sort:updated-desc", "--json", fields)
		if errors.Is(err, errUnchanged) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &list); err != nil {
			return nil, errors.New("无法读取 PR 列表")
		}
	} else {
		raw, err := gh(ctx, "pr", "view", r.Subject, "-R", r.Place, "--json", fields)
		var pr prActivity
		switch {
		case errors.Is(err, errUnchanged):
			pr.Number, _ = strconv.Atoi(r.Subject) // its inline comments are asked below
		case err != nil:
			return nil, err
		case json.Unmarshal(raw, &pr) != nil:
			return nil, errors.New("无法读取 PR")
		}
		list = []prActivity{pr}
	}
	var out []autoEvent
	for _, pr := range list {
		n := strconv.Itoa(pr.Number)
		for _, item := range append(pr.Reviews, pr.Comments...) {
			if item.State == "PENDING" {
				continue
			}
			when := item.SubmittedAt
			if when.IsZero() {
				when = item.CreatedAt
			}
			out = append(out, autoEvent{Key: item.ID, Version: item.State, Subject: n, Actor: item.Author.Login, At: when, Text: item.State + " " + item.Body, URL: pr.URL})
		}
		if r.Event != "github.watch" {
			continue
		}
		out = append(out, pr.states()...)
		raw, err := gh(ctx, "api", "repos/"+r.Place+"/pulls/"+n+"/comments?sort=created&direction=desc&per_page=100")
		if errors.Is(err, errUnchanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var comments []githubItem
		if err = json.Unmarshal(raw, &comments); err != nil {
			return nil, errors.New("无法读取行内评审")
		}
		for _, x := range comments {
			out = append(out, autoEvent{Key: fmt.Sprintf("inline-%d", x.ID), Version: "1", Subject: n, Actor: x.User.Login, Text: x.Body, At: x.Created, URL: x.HTML})
		}
	}
	return out, nil
}
