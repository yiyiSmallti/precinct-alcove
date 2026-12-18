package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Coding task delivery (ADR 0011 决定 4, 设计 3): the executor never
// pushes; the host commits what it left, pushes the worktree's branch with
// the user's own git credentials, fast-forward only and never to the
// default branch, and opens the pull request with the GitHub CLI plugin's
// managed gh. Merging is never the host's to do. Every publish, refused or
// not, is a line of logs/decisions.jsonl.

// codeDelivery implements sidecar.Delivery.
type codeDelivery struct {
	a  *App
	mu sync.Mutex // the published-branches file and the decisions log
}

// publishedBranch is what the host pushed for one worktree: the pull
// request follow-ups and rework push to.
type publishedBranch struct {
	RemoteBranch string    `json:"remoteBranch"`
	URL          string    `json:"url,omitempty"`
	Number       int       `json:"number,omitempty"`
	Head         string    `json:"head"`
	At           time.Time `json:"at"`
}

// GitHubCLIEnv is the variable the GitHub CLI plugin's launch hook sets to
// its managed gh (precinct-cli providers.json).
const GitHubCLIEnv = "PRECINCT_GITHUB_CLI"

var remoteBranchName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

func (d *codeDelivery) file() string {
	return filepath.Join(d.a.Layout.Plugins(), "code-delivery.json")
}

func deliveryKey(plugin, ws, name string) string { return plugin + "\x00" + ws + "\x00" + name }

func (d *codeDelivery) loadLocked() map[string]publishedBranch {
	out := map[string]publishedBranch{}
	if b, err := os.ReadFile(d.file()); err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

func (d *codeDelivery) published(plugin, ws, name string) (publishedBranch, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.loadLocked()[deliveryKey(plugin, ws, name)]
	return p, ok
}

func (d *codeDelivery) record(plugin, ws, name string, p publishedBranch) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := d.loadLocked()
	all[deliveryKey(plugin, ws, name)] = p
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(d.file(), b)
}

// forget drops the worktree's published branch, for a checkout created anew.
func (d *codeDelivery) forget(plugin, ws, name string) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	all := d.loadLocked()
	key := deliveryKey(plugin, ws, name)
	if _, ok := all[key]; !ok {
		return nil
	}
	delete(all, key)
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(d.file(), b)
}

func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// decide appends one delivery decision to logs/decisions.jsonl.
func (d *codeDelivery) decide(rec map[string]any) {
	rec["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	path := filepath.Join(d.a.Layout.Logs(), "decisions.jsonl")
	d.mu.Lock()
	defer d.mu.Unlock()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		d.a.pluginLog("host", "warn", "decisions.jsonl: "+err.Error())
		return
	}
	f.Write(append(line, '\n'))
	f.Sync()
	f.Close()
}

// target resolves a plugin's worktree: its workspace, repository root and
// worktree. A worktree the plugin never started is not permitted.
func (d *codeDelivery) target(plugin, wsID, name string) (*workspace.Workspace, string, *worktree.Info, error) {
	w, err := d.a.Workspaces.Find(wsID)
	if err != nil {
		return nil, "", nil, fmt.Errorf("%w: %v", sidecar.ErrNotPermitted, err)
	}
	info := d.a.PanelTaskWorktree(plugin, wsID, name)
	if info == nil {
		return nil, "", nil, fmt.Errorf("%w: no worktree %s of this plugin in workspace %s", sidecar.ErrNotPermitted, name, wsID)
	}
	if st, err := os.Stat(info.Path); err != nil || !st.IsDir() {
		return nil, "", nil, fmt.Errorf("任务的分支文件夹已不存在：%s", info.Path)
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil, "", nil, err
	}
	return w, root, info, nil
}

func (d *codeDelivery) Commit(_ context.Context, plugin string, req sidecar.CommitRequest) (sidecar.CommitResult, error) {
	_, root, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return sidecar.CommitResult{}, err
	}
	d.a.wtMu.Lock()
	defer d.a.wtMu.Unlock()
	if err := d.takeBack(plugin, req.WorkspaceID, req.Worktree, info); err != nil {
		var off *worktree.OffBranchError
		if errors.As(err, &off) {
			return sidecar.CommitResult{}, sidecar.Refused(err.Error())
		}
		return sidecar.CommitResult{}, err
	}
	committed, sha, err := worktree.Commit(info, root, req.Message, d.a.projectOptions(req.WorkspaceID).GitConfig()...)
	if err != nil {
		return sidecar.CommitResult{}, err
	}
	return sidecar.CommitResult{Committed: committed, SHA: sha}, nil
}

// takeBack puts the worktree's HEAD back on its task branch before the
// host commits or pushes it (worktree.TakeBack); what it took over or could
// not is a line of logs/decisions.jsonl, as the push is.
func (d *codeDelivery) takeBack(plugin, ws, name string, info *worktree.Info) error {
	a, err := worktree.TakeBack(info)
	rec := map[string]any{"kind": "code.branch", "plugin": plugin, "workspace": ws, "worktree": name, "branch": info.Branch}
	var off *worktree.OffBranchError
	switch {
	case errors.As(err, &off):
		rec["outcome"], rec["head"], rec["detail"] = "refused:off_branch", off.Head, err.Error()
	case err != nil || a.From == "":
		return err
	default:
		rec["outcome"], rec["from"], rec["old"], rec["head"], rec["deleted"] = "taken", a.From, a.Old, a.Head, a.Deleted
		d.a.pluginLog("host", "info", fmt.Sprintf("worktree %s: took %s back onto %s at %.8s", name, a.From, info.Branch, a.Head))
	}
	d.decide(rec)
	return err
}

func (d *codeDelivery) Restore(_ context.Context, plugin string, req sidecar.RestoreRequest) (bool, error) {
	_, root, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return false, err
	}
	d.a.wtMu.Lock()
	defer d.a.wtMu.Unlock()
	return worktree.Restore(info, root, req.SHA)
}

func (d *codeDelivery) Publish(ctx context.Context, plugin string, req sidecar.PublishRequest) (sidecar.PublishResult, error) {
	w, root, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return sidecar.PublishResult{}, err
	}
	rec := map[string]any{"kind": "code.publish", "plugin": plugin, "workspace": req.WorkspaceID, "worktree": req.Worktree,
		"update": req.Update, "authorization": req.Authorization}
	refuse := func(reason, detail string) (sidecar.PublishResult, error) {
		rec["outcome"] = "refused:" + reason
		rec["detail"] = detail
		d.decide(rec)
		return sidecar.PublishResult{Reason: reason, Detail: detail}, nil
	}
	if w.OwnerName() != workspace.Personal {
		// Organization code goes through the owner plugin's generation
		// branch of the Issue the card runs (ADR 0011 决定 4, C5, orgcode.go).
		if c, ok := d.a.orgCardOf(plugin, req.WorkspaceID, req.Worktree); ok {
			return d.orgPublish(ctx, plugin, c, req)
		}
		return refuse("org", "组织工作区的代码只交付到组织 Issue：这个任务不属于哪个 Issue 的编码任务")
	}
	if req.Force {
		return refuse("force", "宿主不强推")
	}
	if _, err := worktree.OriginURL(root); err != nil {
		return refuse("no_remote", "仓库没有远端，交付走「合并到工作区」")
	}
	d.a.wtMu.Lock()
	defer d.a.wtMu.Unlock()
	def, err := worktree.DefaultBranch(root)
	if err != nil {
		return refuse("no_default_branch", err.Error())
	}
	prev, published := d.published(plugin, req.WorkspaceID, req.Worktree)
	remote := req.RemoteBranch
	switch {
	case req.Update:
		if !published {
			return refuse("not_published", "这个任务的分支还没推过，先交付再跟进")
		}
		remote = prev.RemoteBranch
	case remote == "":
		remote = "alcove/" + strings.TrimPrefix(info.Branch, "alcove/")
	}
	rec["remoteBranch"] = remote
	if !remoteBranchName.MatchString(remote) || strings.Contains(remote, "..") || strings.HasSuffix(remote, "/") || strings.HasSuffix(remote, ".lock") {
		return refuse("bad_branch", "远端分支名不合法："+remote)
	}
	if remote == def || remote == "HEAD" {
		return refuse("default_branch", "不推默认分支 "+def)
	}
	if published && !req.Update && prev.RemoteBranch != remote {
		return refuse("already_published", "这个任务的分支已推到 "+prev.RemoteBranch)
	}
	if err := d.takeBack(plugin, req.WorkspaceID, req.Worktree, info); err != nil {
		var off *worktree.OffBranchError
		if errors.As(err, &off) {
			return refuse("off_branch", err.Error())
		}
		return sidecar.PublishResult{}, err
	}
	head, err := worktree.Head(info)
	if err != nil {
		return sidecar.PublishResult{}, err
	}
	rec["head"] = head
	if err := worktree.Push(info, remote); err != nil {
		if errors.Is(err, worktree.ErrRemoteMoved) {
			return refuse("remote_moved", "远端分支 "+remote+" 有本地没有的提交（别人推过），没有强推")
		}
		rec["outcome"] = "failed"
		rec["detail"] = err.Error()
		d.decide(rec)
		return sidecar.PublishResult{Reason: "push_failed", Detail: err.Error()}, nil
	}
	out := sidecar.PublishResult{OK: true, Head: head, RemoteBranch: remote}
	next := publishedBranch{RemoteBranch: remote, URL: prev.URL, Number: prev.Number, Head: head, At: time.Now().UTC()}
	if !req.Update && prev.URL == "" {
		gh, env := d.githubCLI(ctx, w, info)
		if gh == "" {
			out.Reason, out.Detail = "no_cli", "没装 GitHub 插件，分支已推送，PR 要手动开"
		} else {
			args := []string{"pr", "create", "--head", remote, "--base", def, "--title", req.Title, "--body", req.Body}
			if req.Draft {
				args = append(args, "--draft")
			}
			url, err := runCLI(ctx, gh, env, info.Path, args...)
			if err != nil {
				out.Reason, out.Detail = "pr_failed", "分支已推送，开 PR 失败："+err.Error()
			} else {
				next.URL = lastLine(url)
				next.Number = prNumber(next.URL)
			}
		}
	}
	out.URL, out.Number = next.URL, next.Number
	if err := d.record(plugin, req.WorkspaceID, req.Worktree, next); err != nil {
		d.a.pluginLog("host", "warn", "recording the published branch: "+err.Error())
	}
	rec["outcome"] = "pushed"
	rec["url"] = next.URL
	if out.Reason != "" {
		rec["detail"] = out.Detail
	}
	d.decide(rec)
	return out, nil
}

func (d *codeDelivery) PRStatus(ctx context.Context, plugin string, req sidecar.CommitRequest) (sidecar.PRStatus, error) {
	w, _, info, err := d.target(plugin, req.WorkspaceID, req.Worktree)
	if err != nil {
		return sidecar.PRStatus{}, err
	}
	if w.OwnerName() != workspace.Personal {
		if c, ok := d.a.orgCardOf(plugin, req.WorkspaceID, req.Worktree); ok {
			return d.orgStatus(ctx, plugin, c, req)
		}
	}
	none := sidecar.PRStatus{State: "none", Checks: []sidecar.PRCheck{}, Threads: []sidecar.PRThread{}}
	prev, ok := d.published(plugin, req.WorkspaceID, req.Worktree)
	if !ok || prev.URL == "" {
		return none, nil
	}
	gh, env := d.githubCLI(ctx, w, info)
	if gh == "" {
		none.State, none.URL, none.Reason = "unknown", prev.URL, "no_cli"
		return none, nil
	}
	raw, err := runCLI(ctx, gh, env, info.Path, "pr", "view", prev.URL, "--json",
		"state,url,mergedAt,closedAt,headRefOid,mergeable,statusCheckRollup,comments,reviews")
	if err != nil {
		return sidecar.PRStatus{}, fmt.Errorf("gh pr view: %w", err)
	}
	out, err := parsePRView([]byte(raw))
	if err != nil || prev.Number == 0 {
		return out, err
	}
	// Review comments on lines of the diff are not in pr view's reviews.
	inline, err := runCLI(ctx, gh, env, info.Path, "api", "--paginate",
		fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments", prev.Number))
	if err != nil {
		return sidecar.PRStatus{}, fmt.Errorf("gh api pulls/%d/comments: %w", prev.Number, err)
	}
	threads, err := parseReviewComments([]byte(inline))
	if err != nil {
		return sidecar.PRStatus{}, err
	}
	out.Threads = append(out.Threads, threads...)
	return out, nil
}

// parseReviewComments maps the REST pulls/{n}/comments list (gh api
// --paginate concatenates pages as adjacent arrays) onto threads.
func parseReviewComments(raw []byte) ([]sidecar.PRThread, error) {
	var out []sidecar.PRThread
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	for dec.More() {
		var page []struct {
			ID   int64  `json:"id"`
			Path string `json:"path"`
			Line int    `json:"line"`
			Body string `json:"body"`
			User struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := dec.Decode(&page); err != nil {
			return nil, fmt.Errorf("gh api pulls/comments answered no JSON: %w", err)
		}
		for _, c := range page {
			if strings.TrimSpace(c.Body) == "" {
				continue
			}
			path := c.Path
			if path != "" && c.Line > 0 {
				path = fmt.Sprintf("%s:%d", c.Path, c.Line)
			}
			out = append(out, sidecar.PRThread{ID: "rc-" + strconv.FormatInt(c.ID, 10), Path: path, Body: c.Body, Author: c.User.Login})
		}
	}
	return out, nil
}

// githubCLI is the managed gh a GitHub CLI plugin's launch hook names, with
// that plugin's variables (its config dir); "" when none is installed.
func (d *codeDelivery) githubCLI(ctx context.Context, w *workspace.Workspace, info *worktree.Info) (string, []string) {
	hooks := d.a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir, Worktree: info.Path})
	for _, env := range hooks.EnvBy {
		if gh := envValue(env, GitHubCLIEnv); gh != "" {
			return gh, env
		}
	}
	return "", nil
}

func runCLI(ctx context.Context, bin string, env []string, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

var prNumberRe = regexp.MustCompile(`/pull/(\d+)`)

func prNumber(url string) int {
	if m := prNumberRe.FindStringSubmatch(url); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// parsePRView maps gh pr view --json onto pr.status.
func parsePRView(raw []byte) (sidecar.PRStatus, error) {
	var v struct {
		State      string `json:"state"`
		URL        string `json:"url"`
		MergedAt   string `json:"mergedAt"`
		ClosedAt   string `json:"closedAt"`
		HeadRefOid string `json:"headRefOid"`
		Mergeable  string `json:"mergeable"`
		Rollup     []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
		Comments []struct {
			ID     string `json:"id"`
			Body   string `json:"body"`
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"comments"`
		Reviews []struct {
			ID     string `json:"id"`
			Body   string `json:"body"`
			State  string `json:"state"`
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"reviews"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return sidecar.PRStatus{}, fmt.Errorf("gh pr view answered no JSON: %w", err)
	}
	out := sidecar.PRStatus{URL: v.URL, MergedAt: v.MergedAt, ClosedAt: v.ClosedAt, Head: v.HeadRefOid, Mergeable: strings.ToLower(v.Mergeable),
		Checks: []sidecar.PRCheck{}, Threads: []sidecar.PRThread{}}
	switch strings.ToUpper(v.State) {
	case "MERGED":
		out.State = "merged"
	case "CLOSED":
		out.State = "closed"
		if v.MergedAt != "" {
			out.State = "merged"
		}
	default:
		out.State = "open"
	}
	for _, c := range v.Rollup {
		name := c.Name
		if name == "" {
			name = c.Context
		}
		out.Checks = append(out.Checks, sidecar.PRCheck{Name: name, State: checkState(c.Status, c.Conclusion, c.State)})
	}
	for _, c := range v.Comments {
		if strings.TrimSpace(c.Body) != "" {
			out.Threads = append(out.Threads, sidecar.PRThread{ID: c.ID, Body: c.Body, Author: c.Author.Login})
		}
	}
	for _, r := range v.Reviews {
		if strings.TrimSpace(r.Body) != "" {
			out.Threads = append(out.Threads, sidecar.PRThread{ID: r.ID, Body: r.Body, Author: r.Author.Login})
		}
	}
	return out, nil
}

func checkState(status, conclusion, state string) string {
	if state != "" { // a commit status context
		switch strings.ToUpper(state) {
		case "SUCCESS":
			return "success"
		case "FAILURE", "ERROR":
			return "failure"
		}
		return "pending"
	}
	if strings.ToUpper(status) != "COMPLETED" {
		return "pending"
	}
	switch strings.ToUpper(conclusion) {
	case "SUCCESS":
		return "success"
	case "SKIPPED", "NEUTRAL":
		return "skipped"
	}
	return "failure"
}
