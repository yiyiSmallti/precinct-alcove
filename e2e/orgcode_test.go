//go:build e2e

// C5 (ADR 0011) and S5 (ADR 0013): an organisation's code Issue, end to
// end, on a real Alcove core with the real daily and cloister plugins, a
// real Cloister (with its stand-in Gitea and Gitea accounts made through
// access: e2e/serve.ts CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1) and a real
// Gatehouse. Member A (the creator, enrolled by serve.ts) assigns
// a code Issue on acme/app to member B, who joins here. B's organisation
// Index takes it, proposes a plan for it (its executor: 编码（组织）) and it
// waits on the task panel (待确认) with the plan in the organisation chat
// (方案待审核, 通过并开工/退回待分派); B approves it; nothing runs before
// that. Then the Index hands the Issue to
// the coding bot's organisation instance as a card placed in B's clone of
// acme/app; the lead's worktree starts from the remote's main, which the
// cloister plugin fetched for Alcove with B's Gitea token (B asked for an
// account on the settings page; access made it and gave this device a
// token; a person gave it write permission in Gitea); the lead plans and
// implements, and once its own checks pass (there is no independent review
// since precinct-dovetail#159) Alcove commits and the cloister plugin pushes
// issue-<id> with the same token (no credential of the organisation's), then
// opens the pull request with that token, B its author (2026-12-19: the bot
// opens it, nobody has to click through the compare page); Cloister claims
// it by the branch; A requests changes; the same Ticket and the same card
// take the rework and push it to the same branch, and the same pull request
// takes it.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - something is pushed before 开工: the branch must not exist and no card
//     may be on the board until the panel's start;
//   - the push goes without B's own credentials or with something of the
//     organisation's: the stand-in Gitea refuses an anonymous push (401)
//     and records whose Basic credentials each push bore and what secret;
//     every push it took since 开工 must be B's account with a token: the
//     one the cloister plugin got from forge-credential and alone hands git
//     (no credential helper or store anywhere in this test), and the lead's
//     model traffic, captured in front of the gateway, must carry the
//     gateway token only: no org_token (a JWT), not the plugin's refresh
//     token, not B's Gitea token;
//   - the lead's passing implementation still waits for a reviewer before
//     the push: the coding task's executors in B's workspace are the lead's
//     alone, and the briefs before the first push are its plan and its
//     implementation, nothing else;
//   - the task's base is fetched without B's credentials (Alcove's own git
//     has none for the organisation's Gitea, so a private repository's
//     fetch dies with "could not read Username"), or not fetched at all:
//     no git read of the stand-in Gitea may be anonymous (this test reads
//     it as A, B clones with a credential given to that one command), B's
//     reads after 开工 are the device's fetch and must bear the token; main
//     moves on after B's clone and the worktree must start from the moved
//     main; B's .git/config, the plugins' logs and decisions.jsonl must not
//     hold any token the plugin was given;
//   - the rework starts a new card or Ticket, or pushes a new branch: the
//     board keeps one card for the Issue, the Issue its ticket, and the
//     second round of the delivery is on the same branch with the new head;
//   - the Index's report of the push is only text: the panel row's
//     deliverable must be the pull request;
//   - the pull request is opened by someone other than B (the project
//     reader, an administrator, a bot), into the wrong base, or twice (the
//     rework's push opening another): the stand-in Gitea must hold exactly
//     one pull request of issue-<id>, B's, into main, and must have taken
//     exactly one POST of its pull request API, B's with the device's token,
//     through the rework too;
//   - the lead in the organisation workspace works without pstack (its
//     plugin is for personal workspaces only): the real @precinct/pstack
//     is installed, and the lead's first brief must reach the model with
//     poteto-mode's SKILL.md loaded, not as a bare `/poteto-mode`;
//   - the conversation reaches Cloister without the Issue: the lead's
//     session must be listed under the Issue as code-owner, with no
//     code-review beside it, and hold the push's approval (answered in
//     Alcove) and the pull request as an artifact.
//
// e2e/org.sh starts the cloud with CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1
// for this test.
// Writes e2e/report/org-code.md.
package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const orgCodeMarker = "C5ORG"

// orgCodePlan is the plan the organisation's Index proposes with its accept:
// the person reviews it before anything is dispatched (Dovetail #113).
const orgCodePlan = "1. 在 greet.go 里让 Greet() 返回「你好」\n2. 跑 go test ./... 验证"

// inboxCard reads one conversation item as it arrives: a card keeps its title,
// its text as the body and the buttons it offers.
func inboxCard(it map[string]any) (title, text string, actions []string) {
	text, _ = it["text"].(string)
	c, ok := it["card"].(map[string]any)
	if !ok {
		return "", text, nil
	}
	title, _ = c["title"].(string)
	text, _ = c["body"].(string)
	list, _ := c["actions"].([]any)
	for _, a := range list {
		if m, ok := a.(map[string]any); ok {
			if label, _ := m["label"].(string); label != "" {
				actions = append(actions, label)
			}
		}
	}
	return title, text, actions
}

// gatewayCapture sits where the devices reach the gateway and keeps every
// request's Authorization and body: what left the device for the model.
type gatewayCapture struct {
	mu   sync.Mutex
	seen []captured
	srv  *http.Server
}

type captured struct{ Auth, Body string }

func startGatewayCapture(listen, target string) (*gatewayCapture, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	g := &gatewayCapture{}
	proxy := httputil.NewSingleHostReverseProxy(u)
	proxy.FlushInterval = -1
	g.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		g.seen = append(g.seen, captured{Auth: r.Header.Get("Authorization") + r.Header.Get("X-Api-Key"), Body: string(body)})
		g.mu.Unlock()
		proxy.ServeHTTP(w, r)
	})}
	go g.srv.Serve(ln)
	return g, nil
}

func (g *gatewayCapture) all() []captured {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]captured(nil), g.seen...)
}

func (g *gatewayCapture) close() { g.srv.Close() }

// orgCodeCloud is the cloud e2e/org.sh starts with its stand-in Gitea and
// Gitea accounts made through access (CLOISTER_E2E_GITEA=1
// CLOISTER_E2E_FORGE=1), and the precinct-pstack checkout; the test is
// skipped without them.
func orgCodeCloud(t *testing.T) (map[string]string, string) {
	t.Helper()
	cloud := map[string]string{}
	for _, k := range []string{"CLOISTER_E2E_ACCESS", "CLOISTER_E2E_BOT", "CLOISTER_E2E_SYNC", "CLOISTER_E2E_ADMIN", "CLOISTER_E2E_GATEWAY_SECRET",
		"CLOISTER_E2E_PROJECT", "CLOISTER_E2E_GITEA", "CLOISTER_E2E_REPO", "CLOISTER_E2E_REPO_DIR", "CLOISTER_E2E_APP_PROJECT",
		"CLOISTER_E2E_CREATOR_ID", "CLOISTER_E2E_MEMBER_ID", "CLOISTER_E2E_FORGE",
		"ALCOVE_E2E_GATEHOUSE", "ALCOVE_E2E_GATEHOUSE_CLOISTER", "ALCOVE_E2E_GATEWAY_LISTEN", "DOVETAIL_DAILY_TGZ", "DOVETAIL_CLOISTER_TGZ"} {
		if cloud[k] = os.Getenv(k); cloud[k] == "" {
			t.Skipf("set %s (e2e/org.sh starts the cloud with CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1 and sets all of them)", k)
		}
	}
	pstackCheckout := os.Getenv("ALCOVE_E2E_PSTACK_DIR")
	if pstackCheckout == "" {
		t.Skip("set ALCOVE_E2E_PSTACK_DIR to a precinct-pstack checkout (e2e/org.sh does)")
	}
	return cloud, pstackCheckout
}

// orgCodeRig is member B's device for an organisation code Issue: a real
// Alcove core with the daily, cloister and pstack plugins, joined to the
// organisation, its model traffic to the organisation's gateway recorded,
// and B's clone of the Issue's repository as that repository's code
// workspace.
type orgCodeRig struct {
	cloud    map[string]string
	work     string
	cfg      app.Config
	a        *app.App
	provider *fakeopenai.Server
	capture  *gatewayCapture
	gw       *gatehouse
	rec      *recorder
	view     *inboxView
	wsID     string
	// clone is B's clone of the repository, the code workspace.
	clone string
	// readerAuth is git's -c that reads the stand-in Gitea as A.
	readerAuth string
	// bLogin is B's Gitea account, which access made; bTokens every token
	// of it the cloister plugin has held (heldTokens).
	bLogin  string
	bTokens []string
	closers []func()
}

// basicAuth is git's -c for one command that reads or writes the stand-in
// Gitea as a member; it never reaches a git config file.
func basicAuth(login, password string) string {
	return "http.extraHeader=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(login+":"+password))
}

// heldTokens are the tokens of B's Gitea account the cloister plugin has
// held: every forge-credential replaces the device's token (access deletes
// the old one), and the plugin asks again now and then; the checks that
// none leaked look for each.
func (g *orgCodeRig) heldTokens() []string {
	if login, token := memberForge(g.cfg.DataDir); login == g.bLogin && token != "" && !slices.Contains(g.bTokens, token) {
		g.bTokens = append(g.bTokens, token)
	}
	return g.bTokens
}

// git runs git as B in dir.
func (g *orgCodeRig) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=B", "-c", "user.email=b@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// remoteGit runs git on a fresh fetch of the stand-in Gitea's branches,
// fetched over HTTP as A, a reader of the repository (readerAuth): with
// ALCOVE_E2E_SANDBOX=1 the cloud is root's and so is the bare repository
// on disk, which this test cannot enter.
func (g *orgCodeRig) remoteGit(args ...string) (string, error) {
	remoteView := filepath.Join(g.work, "remote-view")
	if _, err := os.Stat(remoteView); err != nil {
		if _, err := g.git(g.work, "init", "-q", "--bare", remoteView); err != nil {
			return "", err
		}
	}
	if _, err := g.git(remoteView, "-c", g.readerAuth, "fetch", "-q", "--prune", g.cloud["CLOISTER_E2E_GITEA"]+"/"+g.cloud["CLOISTER_E2E_REPO"]+".git", "+refs/heads/*:refs/heads/*"); err != nil {
		return "", err
	}
	return g.git(remoteView, args...)
}

func (g *orgCodeRig) gitea(method, path string, body any, out any) (int, error) {
	return adminCall(method, g.cloud["CLOISTER_E2E_GITEA"]+path, "", body, out)
}

// giteaPull is a pull request on the stand-in Gitea (GET /_e2e/state).
type giteaPull struct {
	Number  int    `json:"number"`
	State   string `json:"state"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
		Sha string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// pluginPull is the pull request of branch the cloister plugin opened as B
// once it pushed: the only one of the branch on the stand-in Gitea, open,
// B's, into main, its description naming the Issue; and the stand-in took
// exactly one POST of its pull request API since request since (开工), B's
// with the device's token, and none of anyone else's. It returns the pull
// request and the API calls as lines.
func (g *orgCodeRig) pluginPull(t *testing.T, since int, branch, issueID string) (giteaPull, string, error) {
	var state struct {
		Pulls []giteaPull `json:"pulls"`
	}
	if _, err := g.gitea(http.MethodGet, "/_e2e/state", nil, &state); err != nil {
		return giteaPull{}, "", err
	}
	var mine []giteaPull
	for _, p := range state.Pulls {
		if p.Head.Ref == branch {
			mine = append(mine, p)
		}
	}
	var calls []string
	posts := 0
	var err error
	for i, q := range giteaRequests(t, g.cloud["CLOISTER_E2E_GITEA"]) {
		if i < since || !strings.HasPrefix(q.Path, "/api/v1/repos/"+g.cloud["CLOISTER_E2E_REPO"]+"/pulls") || q.Auth {
			continue
		}
		calls = append(calls, fmt.Sprintf("%s %s %d user=%q by=%s", q.Method, q.Path, q.Status, q.User, q.By))
		if q.Method != http.MethodPost {
			continue
		}
		posts++
		if q.User != g.bLogin || q.By != "token" || q.Status != http.StatusCreated {
			err = fmt.Errorf("a pull request POST since 开工 was %q's with a %s (%d), want B's (%s) with the device's token", q.User, q.By, q.Status, g.bLogin)
		}
	}
	lines := strings.Join(calls, "；")
	switch {
	case err != nil:
	case len(mine) != 1:
		err = fmt.Errorf("the stand-in Gitea holds %d pull requests of %s, want the one the plugin opened: %+v", len(mine), branch, mine)
	case posts != 1:
		err = fmt.Errorf("the stand-in Gitea took %d pull request POSTs since 开工, want one", posts)
	case mine[0].User.Login != g.bLogin || mine[0].Base.Ref != "main" || mine[0].State != "open":
		err = fmt.Errorf("the pull request of %s is %+v, want B's (%s), open, into main", branch, mine[0], g.bLogin)
	case !strings.Contains(mine[0].Body, issueID):
		err = fmt.Errorf("the pull request's description does not name the Issue %s: %q", issueID, mine[0].Body)
	}
	if err != nil {
		return giteaPull{}, lines, err
	}
	return mine[0], lines, nil
}

// creator is a fresh token of A, the Issue's creator.
func (g *orgCodeRig) creator(t *testing.T) string {
	var tok struct {
		Token string `json:"token"`
	}
	if _, err := g.gitea(http.MethodPost, "/_e2e/creator-token", nil, &tok); err != nil {
		t.Logf("creator token: %v", err)
	}
	return tok.Token
}

func (g *orgCodeRig) logs() string {
	g.rec.mu.Lock()
	defer g.rec.mu.Unlock()
	return strings.Join(g.rec.logs, "\n")
}

// close stops what startOrgCode started, newest first; a failed test
// first leaves the sidecars' log, the inbox and the gateway's tail, and
// with ALCOVE_E2E_DUMP the model bodies and the data folder.
func (g *orgCodeRig) close(t *testing.T) {
	if t.Failed() && g.rec != nil {
		tail := ""
		if g.gw != nil {
			tail = g.gw.tail()
		}
		t.Logf("sidecar log:\n%s\ninbox: %s\ngatehouse:\n%s", g.logs(), strings.Join(g.view.texts(), " | "), tail)
		if dir := os.Getenv("ALCOVE_E2E_DUMP"); dir != "" {
			os.WriteFile(filepath.Join(dir, "model-bodies.txt"), []byte(strings.Join(g.provider.Bodies(), "\n\n=====\n\n")), 0o644)
			exec.Command("cp", "-R", g.cfg.DataDir, filepath.Join(dir, "data")).Run()
		}
	}
	for i := len(g.closers) - 1; i >= 0; i-- {
		g.closers[i]()
	}
}

// orgIssueView is an Issue as its creator reads it from the project service.
type orgIssueView struct {
	Issue struct {
		State      string `json:"state"`
		TicketID   string `json:"ticket_id"`
		Generation int    `json:"generation"`
	} `json:"issue"`
	Deliveries []struct {
		Round      int    `json:"round"`
		Generation int    `json:"generation"`
		State      string `json:"state"`
		Reference  struct {
			Branch string `json:"branch"`
			PR     int    `json:"pr"`
			SHA    string `json:"sha"`
			URL    string `json:"url"`
		} `json:"reference"`
	} `json:"deliveries"`
}

// issueSessions waits for the Issue's conversation in Cloister's session
// repository (ADR 0013 S5): the lead's (code-owner) holding both pushes'
// approvals, answered in Alcove, and pull request pr as an artifact. No
// reviewer's (code-review) may be beside it: a coding task has no independent
// review since precinct-dovetail#159. It returns what it saw.
func (g *orgCodeRig) issueSessions(issueID string, pr int) (string, error) {
	syncURL, admin := g.cloud["CLOISTER_E2E_SYNC"], g.cloud["CLOISTER_E2E_ADMIN"]
	type sessionRow struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		IssueID string `json:"issue_id"`
		Card    any    `json:"card"`
	}
	var sessions []sessionRow
	var events []map[string]any
	var lead sessionRow
	var readErr error
	err := waitFor(func() bool {
		var list struct {
			Sessions []sessionRow `json:"sessions"`
		}
		if _, readErr = adminCall(http.MethodGet, syncURL+"/v1/sessions?issue="+url.QueryEscape(issueID), admin, nil, &list); readErr != nil {
			return false
		}
		sessions = list.Sessions
		kinds := map[string]bool{}
		for _, s := range sessions {
			kinds[s.Kind] = true
			if s.Kind == "code-owner" {
				lead = s
			}
		}
		if !kinds["code-owner"] {
			return false
		}
		var page struct {
			Events []map[string]any `json:"events"`
		}
		if _, err := adminCall(http.MethodGet, syncURL+"/v1/sessions/"+lead.ID+"/events?limit=500", admin, nil, &page); err != nil {
			return false
		}
		events = page.Events
		approvals, prs := 0, 0
		for _, e := range events {
			if e["type"] == "approval" && e["answeredIn"] == "alcove" && e["tool"] == "worktree.publish" {
				approvals++
			}
			if e["type"] == "artifact" && e["kind"] == "pr" && strings.Contains(fmt.Sprint(e["url"]), fmt.Sprintf("/pulls/%d", pr)) {
				prs++
			}
		}
		return approvals >= 2 && prs >= 1
	}, 3*time.Minute)
	for _, s := range sessions {
		if s.Kind == "code-review" && err == nil {
			err = fmt.Errorf("session %s is listed as code-review for the Issue, though a coding task has no reviewer", s.ID)
		}
	}
	detail := fmt.Sprintf("%d 个会话 %+v；主理会话 %d 条事件", len(sessions), sessions, len(events))
	if err != nil {
		// Everything in the repository, to tell a missing link from a missing upload.
		var all struct {
			Sessions []map[string]any `json:"sessions"`
		}
		if readErr != nil {
			detail += "；读会话仓库失败：" + readErr.Error()
		}
		adminCall(http.MethodGet, syncURL+"/v1/sessions", admin, nil, &all)
		for _, s := range all.Sessions {
			detail += fmt.Sprintf("；仓库里 %v kind=%v issue=%v status=%v tasks=%v", s["id"], s["kind"], s["issue_id"], s["status"], s["tasks"])
		}
	}
	return detail, err
}

// gatewayOnly checks what the executors sent the gateway, the captured
// requests whose body executor picks: there are some, and each bore the
// gateway token, never an org_token (a JWT), the cloister plugin's refresh
// token, B's Gitea token or one of secrets. It returns how many there were
// and how many tokens they bore.
func (g *orgCodeRig) gatewayOnly(executor func(body string) bool, secrets ...string) (int, int, error) {
	refresh := ""
	filepath.WalkDir(g.cfg.DataDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || refresh != "" || !strings.HasSuffix(p, ".json") || !strings.Contains(p, "cloister") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if m := regexp.MustCompile(`"refresh_token":\s*"([^"]+)"`).FindSubmatch(b); m != nil {
			refresh = string(m[1])
		}
		return nil
	})
	var err error
	n, auths := 0, map[string]bool{}
	for _, c := range g.capture.all() {
		if !executor(c.Body) {
			continue
		}
		n++
		auths[strings.TrimPrefix(c.Auth, "Bearer ")] = true
		switch {
		case strings.Contains(c.Auth, "eyJ") || strings.Contains(c.Body, "eyJhbGci"):
			err = errors.New("an executor's request carried a JWT (an org_token)")
		case refresh != "" && (strings.Contains(c.Auth, refresh) || strings.Contains(c.Body, refresh)):
			err = errors.New("an executor's request carried the plugin's refresh token")
		case slices.ContainsFunc(g.heldTokens(), func(t string) bool { return strings.Contains(c.Body, t) || strings.Contains(c.Auth, t) }):
			err = errors.New("an executor's request carried B's Gitea token")
		}
		for _, s := range secrets {
			if strings.Contains(c.Auth, s) || strings.Contains(c.Body, s) {
				err = fmt.Errorf("an executor's request carried %q", s)
			}
		}
	}
	switch {
	case err != nil:
	case n == 0:
		err = errors.New("no executor request went through the gateway: nothing was captured")
	case refresh == "":
		err = errors.New("the cloister plugin's refresh token was not found to compare against")
	case len(auths) == 0 || auths[""]:
		err = fmt.Errorf("executor requests without the gateway token: %d distinct", len(auths))
	}
	return n, len(auths), err
}

// pushes checks the pushes the stand-in Gitea took since request since
// (its count when 开工 was pressed): it refuses an anonymous push (401, as
// Gitea does) and the cloister plugin's git sends B's token, so each one
// taken must be B's account with the device's token (A's push to main came
// before). It returns them as lines.
func (g *orgCodeRig) pushes(t *testing.T, since int) ([]string, error) {
	var err error
	var receive []string
	taken := 0
	for i, q := range giteaRequests(t, g.cloud["CLOISTER_E2E_GITEA"]) {
		if i < since || !strings.Contains(q.Path, "git-receive-pack") {
			continue
		}
		receive = append(receive, fmt.Sprintf("%s %s %d user=%q by=%s", q.Method, q.Path, q.Status, q.User, q.By))
		if q.Status < 300 {
			taken++
			if q.User != g.bLogin || q.By != "token" {
				err = fmt.Errorf("a push the stand-in Gitea took since 开工 was %q's with a %s, want B's (%s) with the device's token", q.User, q.By, g.bLogin)
			}
		}
	}
	if err == nil && taken == 0 {
		err = errors.New("the stand-in Gitea took no git-receive-pack for the push")
	}
	return receive, err
}

// startOrgCode brings B's device up, each stage a step of r: the gateway
// behind its recorder, Alcove, the plugins, B joining the organisation,
// and B's clone of acme/app as its code workspace. It returns the rig with
// ok false when a stage failed (the rig still needs closing).
func startOrgCode(t *testing.T, r *report, work string, cloud map[string]string, pstackCheckout string, provider *fakeopenai.Server) (*orgCodeRig, bool) {
	ctx := context.Background()
	// No git here, Alcove's or the plugins', has a credential of its own:
	// neither the user's git configuration (credential helpers, a keychain)
	// nor the system's.
	noGitConfig := filepath.Join(work, "gitconfig-empty")
	if err := os.WriteFile(noGitConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", noGitConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	g := &orgCodeRig{cloud: cloud, work: work, provider: provider, cfg: testHost(t, work)}
	access, admin, projectAPI := cloud["CLOISTER_E2E_ACCESS"], cloud["CLOISTER_E2E_ADMIN"], cloud["CLOISTER_E2E_PROJECT"]
	giteaURL, repoName := cloud["CLOISTER_E2E_GITEA"], cloud["CLOISTER_E2E_REPO"]

	// The gateway, behind a recorder at the address the devices are given.
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	innerAddr := inner.Addr().String()
	inner.Close()
	gwCloud := map[string]string{}
	for k, v := range cloud {
		gwCloud[k] = v
	}
	gwCloud["ALCOVE_E2E_GATEWAY_LISTEN"] = innerAddr
	g.gw, err = startGatehouse(filepath.Join(work, "gatehouse"), gwCloud, provider.URL)
	if err == nil {
		g.closers = append(g.closers, g.gw.stop)
		g.capture, err = startGatewayCapture(cloud["ALCOVE_E2E_GATEWAY_LISTEN"], "http://"+innerAddr)
	}
	r.step("网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包）", err, cloud["ALCOVE_E2E_GATEWAY_LISTEN"])
	if err != nil {
		return g, false
	}
	g.closers = append(g.closers, g.capture.close)

	pub, priv, _ := ed25519.GenerateKey(nil)
	g.view = &inboxView{items: map[string]map[string]any{}}
	g.rec = &recorder{ui: map[string]sidecar.Contribution{}}
	cfg := &g.cfg
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = g.rec
	cfg.Inbox = g.view.post
	// The cloister plugin declares code_delivery (ADR 0011 C5); run as this branch's version.
	cfg.AlcoveVersion = alcoveVersion
	cfg.Answerer = &scriptedAnswerer{outcome: "allowed-once"}
	a := testApp(t, work, *cfg)
	g.a = a
	err = a.Start(ctx)
	r.step("Alcove 起来", err, "")
	if err != nil {
		return g, false
	}
	g.closers = append(g.closers, func() { a.Close() })
	a.Sidecars.Backoff = 100 * time.Millisecond
	// The coding bot's hands take Claude Code or Codex (bot.json); here the
	// Index runtime stands in as Codex, so its turns reach the scripted
	// model through the gateway like any executor's. Like Codex it does not
	// read Alcove's bot-memory variables: what a bot's executor may read is
	// the bot sandbox's to say, as it is for the real one (Index's own
	// guard would ask the sandbox about the folders it hides, and fail).
	standin := filepath.Join(work, "codex-standin")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	err = os.WriteFile(standin, []byte("#!/bin/sh\nunset ALCOVE_DENY_DIRS ALCOVE_READONLY_DIRS ALCOVE_SEALED_DIRS ALCOVE_READ_DIRS ALCOVE_BOT_MEMORY_HOME\nexec "+
		quote(cfg.Node)+" "+quote(cfg.IndexBin)+` "$@"`+"\n"), 0o755)
	if err == nil {
		err = a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: standin,
			Args: []string{"--home", filepath.Join(work, "codex-home")}})
	}
	if err != nil {
		r.step("Index 作为 Codex 登记为执行者", err, "")
		return g, false
	}
	a.Sidecars.Services.Log = func(plugin, level, msg string) { g.rec.log(plugin, level, msg) }
	stubs := filepath.Join(work, "stubs")
	os.MkdirAll(stubs, 0o755)
	for _, name := range []string{"open", "xdg-open"} {
		os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	}
	// A's Gitea password: A reads the repository and moves its main with it.
	// B's Gitea access is only what Cloister gives B's device (below).
	var memberPW struct {
		Alice string `json:"alice"`
	}
	if _, err = adminCall(http.MethodGet, giteaURL+"/_e2e/credentials", "", nil, &memberPW); err != nil || memberPW.Alice == "" {
		r.step("替身 Gitea 给出 A 的 git 密码", fmt.Errorf("%v (empty: %t)", err, memberPW.Alice == ""), "")
		return g, false
	}
	g.readerAuth = basicAuth("alice", memberPW.Alice)
	a.Sidecars.Env = append(a.Sidecars.Env,
		"GIT_CONFIG_GLOBAL="+noGitConfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"ALCOVE_DATA_DIR="+cfg.DataDir,
		"PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PRECINCT_CLOISTER_BOT_URL="+cloud["CLOISTER_E2E_BOT"],
		"PRECINCT_CLOISTER_SYNC_URL="+cloud["CLOISTER_E2E_SYNC"],
		// The project service runs apart from access in the test cloud.
		"PRECINCT_CLOISTER_PROJECT_URL="+projectAPI,
		"PRECINCT_CLOISTER_PENDING_POLL=300ms",
		"PRECINCT_CLOISTER_LEASE_RENEW=2s",
		"PRECINCT_DAILY_IDLE_AFTER=20s",
		`DAILY_CODE_LIMITS={"wakeMs":2000,"wakeMaxMs":4000}`,
	)
	// pstack as Alcove ships it (preinstalled), packed from its checkout.
	for _, src := range []string{cloud["DOVETAIL_DAILY_TGZ"], cloud["DOVETAIL_CLOISTER_TGZ"], packPstack(t, pstackCheckout, t.TempDir())} {
		if err == nil {
			err = installSigned(ctx, a, priv, src, work)
		}
	}
	if err == nil {
		err = waitFor(func() bool {
			d, _ := a.Sidecars.Status(dailyPlugin)
			c, _ := a.Sidecars.Status(cloisterPlugin)
			return d.State == sidecar.Running && c.State == sidecar.Running
		}, 60*time.Second)
	}
	r.step("装上 daily 与 cloister 两个插件（签名包），边车都在运行", err, "")
	if err != nil {
		return g, false
	}

	// B joins: the settings page, the stand-in WeCom's sign-in, the admin's approval.
	page := func() string { return g.rec.raw(cloisterPlugin + "#" + cloisterPage) }
	values := func(v map[string]any) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"values": v})
		return b
	}
	err = a.Sidecars.UIAction(ctx, cloisterPlugin, cloisterPage, "join", values(map[string]any{"server_url": access, "device_name": "B 的设备"}))
	var signIn string
	if err == nil && waitFor(func() bool {
		signIn = regexp.MustCompile(`https?://[^\s"\\]+/v1/access/wecom/authorize[^\s"\\]*`).FindString(pageText(page()))
		return signIn != ""
	}, 30*time.Second) != nil {
		err = errors.New("the settings page never showed the sign-in address")
	}
	if err == nil {
		var resp *http.Response
		if resp, err = http.Get(signIn); err == nil {
			resp.Body.Close()
		}
	}
	if err == nil {
		err = waitFor(func() bool { return strings.Contains(pageText(page()), "等待组织管理员批准") }, 30*time.Second)
	}
	var pending []map[string]any
	if err == nil {
		_, err = adminCall(http.MethodGet, access+"/v1/admin/devices?state=pending", admin, nil, &pending)
	}
	if err == nil && len(pending) != 1 {
		err = fmt.Errorf("%d pending devices, want B's", len(pending))
	}
	if err == nil {
		_, err = adminCall(http.MethodPost, fmt.Sprintf("%s/v1/admin/devices/%v/approve", access, pending[0]["device_id"]), admin, nil, nil)
	}
	if err == nil {
		err = waitFor(func() bool { return strings.Contains(pageText(page()), "（本机）：主力") }, 60*time.Second)
	}
	r.step("B 扫码加入、管理员批准；组织的日常 bot 以本机为主力", err, lineWith(pageText(page()), "主力"))
	if err != nil {
		return g, false
	}

	// B joined by WeCom, not with an invite: no Gitea account yet. B asks for
	// one on the settings page; access makes it in Gitea and hands this
	// device a token for it (forge-credential); a person gives the account
	// write permission on acme/app in Gitea, as the site's policy says.
	err = waitFor(func() bool {
		return strings.Contains(page(), `"forge_create"`) || strings.Contains(pageText(page()), "Gitea 账号：")
	}, 60*time.Second)
	if err == nil && !strings.Contains(pageText(page()), "Gitea 账号：") {
		err = a.Sidecars.UIAction(ctx, cloisterPlugin, cloisterPage, "forge_create", values(map[string]any{}))
	}
	if err == nil {
		err = waitFor(func() bool {
			g.bLogin, _ = memberForge(cfg.DataDir)
			return g.bLogin != "" && len(g.heldTokens()) > 0 && strings.Contains(pageText(page()), "Gitea 账号："+g.bLogin)
		}, 60*time.Second)
	}
	if err == nil {
		_, err = g.gitea(http.MethodPost, "/_e2e/collaborators", map[string]any{"login": g.bLogin, "write": true}, nil)
	}
	// B, the person, clones with the account's password, as A does.
	var bPassword string
	if err == nil {
		var pw map[string]string
		if _, err = g.gitea(http.MethodGet, "/_e2e/credentials", nil, &pw); err == nil && pw[g.bLogin] == "" {
			err = fmt.Errorf("the stand-in Gitea has no password for %s", g.bLogin)
		}
		bPassword = pw[g.bLogin]
	}
	r.step("B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限", err,
		lineWith(pageText(page()), "Gitea"))
	if err != nil {
		return g, false
	}

	// B's clone of acme/app becomes the repository's code workspace here.
	clone := filepath.Join(work, "app")
	g.clone = clone
	_, err = g.git(work, "-c", basicAuth(g.bLogin, bPassword), "clone", "-q", giteaURL+"/"+repoName+".git", clone)
	var w *workspace.Workspace
	if err == nil {
		w, err = a.CreateWorkspace(ctx, "app", clone)
	}
	if err == nil {
		g.wsID = w.ID
		err = waitFor(func() bool { return strings.Contains(pageText(page()), "mark:"+w.ID) }, 20*time.Second)
	}
	if err == nil {
		err = a.Sidecars.UIAction(ctx, cloisterPlugin, cloisterPage, "mark_apply:"+w.ID, values(map[string]any{"mark:" + w.ID: "repo:" + repoName}))
	}
	if err == nil {
		err = waitFor(func() bool { return owner(a, w.ID, cloisterPlugin) == nil }, 30*time.Second)
	}
	r.step("B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件", err, clone)
	return g, err == nil
}

func TestOrgCode(t *testing.T) {
	cloud, pstackCheckout := orgCodeCloud(t)
	projectAPI := cloud["CLOISTER_E2E_PROJECT"]
	repoName, appProject := cloud["CLOISTER_E2E_REPO"], cloud["CLOISTER_E2E_APP_PROJECT"]
	memberB := cloud["CLOISTER_E2E_MEMBER_ID"]
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → 插件以成员身份开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌", file: "org-code.md"}
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s · %s · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · %s", runtime.GOOS, runtime.GOARCH,
			filepath.Base(cloud["DOVETAIL_DAILY_TGZ"]), filepath.Base(cloud["DOVETAIL_CLOISTER_TGZ"]), time.Now().UTC().Format(time.RFC3339)), true)
	}()

	// The lead edits B's worktree; the test finds it.
	var wsID string
	var a *app.App
	worktreeDir := func() string {
		if a == nil || wsID == "" {
			return ""
		}
		list, _ := a.Tasks.List(wsID)
		for _, task := range list {
			if task.Worktree != nil && task.Worktree.Path != "" {
				return task.Worktree.Path
			}
		}
		return ""
	}
	var briefsMu sync.Mutex
	var briefs []string
	greet := func(text string) {
		wt := worktreeDir()
		if wt == "" {
			t.Logf("model: no worktree to edit")
			return
		}
		os.WriteFile(filepath.Join(wt, "greet.go"), []byte("package app\n\n// Greet says hello.\nfunc Greet() string { return \""+text+"\" }\n"), 0o644)
	}
	pass := func(stage, what string) string {
		return "阶段：" + stage + " · 结论：PASS\n改了什么：" + what + "\n证据：go test ./... 通过"
	}

	provider, err := fakeopenai.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	userTexts := func(msgs []fakeopenai.Message) (first, last string) {
		for _, m := range msgs {
			if m.Role != "user" {
				continue
			}
			text := strings.Join(m.Texts, "\n")
			if first == "" {
				first = text
			}
			if isBrief(text) {
				last = text
			}
		}
		return first, last
	}
	// The lead: it plans, implements and takes the rework A asks for on the
	// pull request.
	provider.Answer = func(msgs []fakeopenai.Message) (string, bool) {
		first, last := userTexts(msgs)
		if !isBrief(first) || !isBrief(last) {
			return "好", true
		}
		briefsMu.Lock()
		briefs = append(briefs, last)
		briefsMu.Unlock()
		switch {
		case strings.Contains(last, "你好，世界"):
			greet("你好，世界")
			return pass("跟进", "按评审意见把问候改成「你好，世界」"), true
		case strings.Contains(last, "/poteto-mode"):
			return "阶段：计划\n目标：Greet 说你好\nplaybook：feature\n检查：go test\n完成条件：Greet() == \"你好\"", true
		case strings.Contains(last, "阶段：实现与自检"):
			greet("你好")
			return pass("实现与自检", "Greet 说你好"), true
		}
		return "阶段：未知 · 结论：BLOCKED", true
	}
	// The organisation's Index: the Issue's issue.assigned is accepted for
	// 编码（组织）; a review that comes as a card of its own goes to the
	// Issue's ticket.
	ticketRe := regexp.MustCompile(`tkt_[A-Za-z0-9_-]+`)
	provider.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		at, id, text := -1, "", ""
		for i, m := range msgs {
			for _, p := range m.Texts {
				if card, ok := candidateCard(p); m.Role == "user" && ok {
					at, id, text = i, card.TriggerID, card.Text
				}
			}
		}
		if at < 0 || !strings.Contains(strings.Join(msgs[at].Texts, "\n"), orgCodeMarker) && !strings.Contains(text, "你好，世界") {
			return nil
		}
		for _, m := range msgs[at+1:] {
			if m.Role == "tool" {
				return nil
			}
		}
		if strings.Contains(text, "你好，世界") {
			ticket := ""
			for _, m := range msgs {
				for _, p := range m.Texts {
					if x := ticketRe.FindString(p); x != "" {
						ticket = x
					}
				}
			}
			if ticket == "" {
				return nil
			}
			return &fakeopenai.ToolCall{Name: "orchestrator_route", Args: map[string]any{"decisions": []any{map[string]any{
				"kind": "attach", "trigger_id": id, "ticket_id": ticket}}}}
		}
		return &fakeopenai.ToolCall{Name: "orchestrator_route", Args: map[string]any{"decisions": []any{map[string]any{
			"kind": "accept", "trigger_id": id, "title": "让 Greet 说你好", "acknowledgement": "接了：让 Greet 说你好，交给编码（组织）",
			"plan": orgCodePlan, "worktree_name": "greet-hello", "executor": "code"}}}}
	}

	rig, ok := startOrgCode(t, r, work, cloud, pstackCheckout, provider)
	defer rig.close(t)
	if !ok {
		return
	}
	a, wsID = rig.a, rig.wsID
	cfg, view, capture := rig.cfg, rig.view, rig.capture
	remoteGit, gitea, git := rig.remoteGit, rig.gitea, rig.git
	creator := func() string { return rig.creator(t) }

	// main moves on after B's clone: only a fetch finds where it is now.
	cloneHead, _ := git(rig.clone, "rev-parse", "HEAD")
	aWork := filepath.Join(work, "a-main")
	_, err = git(work, "-c", rig.readerAuth, "clone", "-q", cloud["CLOISTER_E2E_GITEA"]+"/"+repoName+".git", aWork)
	if err == nil {
		err = os.WriteFile(filepath.Join(aWork, "NOTES.md"), []byte("# notes\n"), 0o644)
	}
	if err == nil {
		_, err = git(aWork, "add", "NOTES.md")
	}
	if err == nil {
		_, err = git(aWork, "commit", "-q", "-m", "notes")
	}
	if err == nil {
		_, err = git(aWork, "-c", rig.readerAuth, "push", "-q", "origin", "HEAD:refs/heads/main")
	}
	var mainSHA string
	if err == nil {
		mainSHA, err = remoteGit("rev-parse", "refs/heads/main")
	}
	if err == nil && (mainSHA == "" || mainSHA == cloneHead) {
		err = fmt.Errorf("main is %q, B's clone is at %s", mainSHA, cloneHead)
	}
	r.step("B 克隆之后 A 往 main 推了一个提交：B 的 clone 落后于远端的默认分支", err, fmt.Sprintf("clone %s，main %s", cloneHead, mainSHA))
	if err != nil {
		return
	}

	// A assigns a code Issue to B.
	issuePath := func(id string) string { return fmt.Sprintf("%s/v1/projects/%s/issues/%s", projectAPI, appProject, id) }
	var made struct {
		ID string `json:"id"`
	}
	_, err = adminCall(http.MethodPost, fmt.Sprintf("%s/v1/projects/%s/issues", projectAPI, appProject), creator(), map[string]any{
		"title": orgCodeMarker + " 让 Greet 说你好", "body": "Greet() 返回 \"你好\"", "assignee": memberB, "kind": "code", "repo": repoName, "review": true}, &made)
	if err == nil && made.ID == "" {
		err = errors.New("the Issue came back without an id")
	}
	issueID := made.ID
	branch := "issue-" + issueID
	issue := func() orgIssueView {
		var v orgIssueView
		adminCall(http.MethodGet, issuePath(issueID), creator(), nil, &v)
		return v
	}
	// The plan item in the organisation chat: the Index posts a receipt when it
	// takes the Issue and the plan under the same item once it has one.
	var planTitle, planText string
	var planActions []string
	findPlan := func() bool {
		view.mu.Lock()
		defer view.mu.Unlock()
		for _, it := range view.items {
			title, _, _ := inboxCard(it)
			if strings.Contains(title, "Issue 方案") {
				planTitle, planText, planActions = inboxCard(it)
				return true
			}
		}
		return false
	}
	// The Index's plan is the Ticket it accepted, waiting for B on the panel.
	var row app.PanelTask
	findRow := func() bool {
		for _, p := range a.PanelTasks() {
			if p.Plugin == dailyPlugin && p.ParentID == "" && strings.Contains(p.Title, "Greet") {
				row = p
				return true
			}
		}
		return false
	}
	if err == nil {
		err = waitFor(func() bool {
			if !findRow() {
				return false
			}
			for _, act := range row.Actions {
				if act.ID == "start" {
					return true
				}
			}
			return false
		}, 3*time.Minute)
	}
	if err == nil {
		err = waitFor(func() bool { return issue().Issue.State == "awaiting" }, 60*time.Second)
	}
	// The plan itself arrives for review, with its buttons, before anything runs.
	if err == nil {
		err = waitFor(func() bool {
			return findPlan() && strings.Contains(planTitle, "待审核") && strings.Contains(planText, orgCodePlan) &&
				strings.Contains(strings.Join(planActions, " "), "通过并开工")
		}, 60*time.Second)
	}
	if err != nil && issueID != "" {
		v, _ := json.Marshal(issue())
		t.Logf("Issue: %s", v)
	}
	r.step("A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting", err,
		fmt.Sprintf("Issue %s；面板 %q %s；方案 %q %s", issueID, row.Title, row.State, planTitle, strings.Join(planActions, "、")))
	if err != nil {
		return
	}
	cards := func() []boardCardView {
		list, _ := a.OrgBoard.List()
		var out []boardCardView
		for _, c := range list {
			if c.Project != nil && c.Project.IssueID == issueID {
				out = append(out, boardCardView{ID: c.ID, Assignee: c.Assignee, WorkspaceID: c.WorkspaceID, State: c.State, Generation: c.Project.Generation})
			}
		}
		return out
	}
	if _, gerr := remoteGit("rev-parse", "--verify", "refs/heads/"+branch); gerr == nil {
		err = fmt.Errorf("%s exists before 开工", branch)
	} else if n := len(cards()); n > 0 {
		err = fmt.Errorf("%d cards for the Issue before 开工", n)
	}
	r.step("开工之前没有卡片，远端没有 "+branch, err, "")
	if err != nil {
		return
	}

	// 开工.
	startedAt := len(giteaRequests(t, cloud["CLOISTER_E2E_GITEA"]))
	err = a.EditPanelTask(ctx, dailyPlugin, row.ID, map[string]any{"action": "start"})
	var card boardCardView
	if err == nil {
		err = waitFor(func() bool {
			if cs := cards(); len(cs) == 1 {
				card = cs[0]
				return true
			}
			return false
		}, 2*time.Minute)
	}
	if err == nil && (card.Assignee != app.OrgCodeID || card.WorkspaceID != wsID) {
		err = fmt.Errorf("the card is %+v, want it for %s in workspace %s", card, app.OrgCodeID, wsID)
	}
	// Approving took the plan's buttons away: the review is answered.
	if err == nil {
		err = waitFor(func() bool {
			return findPlan() && strings.Contains(planTitle, "已通过") && len(planActions) == 0
		}, 60*time.Second)
	}
	if err != nil {
		findRow()
		v, _ := json.Marshal(row)
		t.Logf("panel row after 开工: %s", v)
	}
	r.step("B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮", err,
		fmt.Sprintf("%+v；方案 %q", card, planTitle))
	if err != nil {
		return
	}

	// The lead's worktree: from the remote's main, fetched with B's token.
	var bases []string
	err = waitFor(func() bool {
		bases = bases[:0]
		list, _ := a.Tasks.List(wsID)
		for _, task := range list {
			if task.Worktree != nil && task.Worktree.Path != "" {
				bases = append(bases, task.Worktree.Base)
			}
		}
		return len(bases) > 0
	}, 2*time.Minute)
	for _, b := range bases {
		if err == nil && b != mainSHA {
			err = fmt.Errorf("a task's worktree starts at %s, want the remote's main %s (B's clone was at %s)", b, mainSHA, cloneHead)
		}
	}
	var reads []string
	if err == nil {
		byB := 0
		for i, q := range giteaRequests(t, cloud["CLOISTER_E2E_GITEA"]) {
			if !strings.Contains(q.Path, "git-upload-pack") {
				continue
			}
			who := q.User
			if who == "" && q.Auth {
				who = "reader-token"
			}
			if i >= startedAt {
				reads = append(reads, fmt.Sprintf("%s %s %d user=%q", q.Method, q.Path, q.Status, who))
			}
			switch {
			case who == "" && err == nil:
				// No credential, or one the stand-in Gitea does not know.
				err = fmt.Errorf("the stand-in Gitea got an anonymous git read (request %d, 开工 at %d): %s %s %d", i, startedAt, q.Method, q.Path, q.Status)
			case i >= startedAt && q.User == rig.bLogin && q.Status < 300:
				if q.By != "token" {
					err = fmt.Errorf("B's git read after 开工 bore B's %s, want the device's token", q.By)
				}
				byB++
			}
		}
		if err == nil && byB == 0 {
			err = errors.New("no git read of B's reached the stand-in Gitea after 开工: the base was not fetched with B's token")
		}
	}
	if err == nil {
		err = noCredential(rig.bLogin, rig.heldTokens(), map[string]string{
			"B 的 .git/config": readFile(filepath.Join(rig.clone, ".git", "config")),
			"插件的日志":           rig.logs(),
			"decisions.jsonl": readFile(filepath.Join(cfg.DataDir, "logs", "decisions.jsonl")),
		})
	}
	r.step("编码任务的 worktree 从远端 main 起（B 克隆之后的那个提交）：cloister 插件替 Alcove 用 B 的 Gitea 令牌 fetch，替身 Gitea 没收到匿名的读；令牌不在 B 的 .git/config、插件日志和 decisions.jsonl 里", err,
		fmt.Sprintf("base %v；开工后的读 %s", bases, strings.Join(reads, "；")))
	if err != nil {
		return
	}

	// The coding task's push: issue-<id>, B's git, no force.
	var head1, lastShow string
	err = waitFor(func() bool {
		out, gerr := remoteGit("show", "refs/heads/"+branch+":greet.go")
		if gerr == nil && strings.Contains(out, `"你好"`) {
			head1, _ = remoteGit("rev-parse", "refs/heads/"+branch)
			return true
		}
		lastShow = out
		if gerr != nil {
			lastShow = gerr.Error()
		}
		return false
	}, 6*time.Minute)
	if err != nil {
		err = fmt.Errorf("%w; last git show: %s", err, lastShow)
	}
	var receive []string
	if err == nil {
		receive, err = rig.pushes(t, startedAt)
	}
	// Straight from the lead's pass to the push: its plan and its
	// implementation were all the executors were briefed with, and the lead
	// was the coding task's only executor.
	briefsMu.Lock()
	stages := briefStages(briefs)
	briefsMu.Unlock()
	if err == nil && strings.Join(stages, "→") != "计划→实现与自检" {
		err = fmt.Errorf("the briefs before the push asked for %v, want the plan and the implementation alone", stages)
	}
	executors, eerr := codeExecutors(a, wsID)
	if err == nil {
		err = eerr
	}
	r.step("计划 → 实现与自检通过后直接推到 "+branch+"（推之前执行者只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B 的账号、带的是令牌", err,
		fmt.Sprintf("head %s；简报 %s；执行者 %v；%s", head1, strings.Join(stages, "→"), executors, strings.Join(receive, "；")))
	if err != nil {
		return
	}
	// The plugin opened the pull request as B once it pushed; the Ticket's
	// delivery is that pull request.
	var pull giteaPull
	var pullCalls, delivered string
	err = waitFor(func() bool {
		findRow()
		if row.Deliverable != nil && strings.Contains(row.Deliverable.URL, "/pulls/") {
			delivered = row.Deliverable.URL
			return true
		}
		return false
	}, 90*time.Second)
	if err == nil {
		pull, pullCalls, err = rig.pluginPull(t, startedAt, branch, issueID)
	}
	if err == nil && delivered != pull.HTMLURL {
		err = fmt.Errorf("the panel's delivery is %s, want the pull request %s", delivered, pull.HTMLURL)
	}
	r.step("cloister 插件推完就用 B 的 Gitea 令牌开了 PR：替身 Gitea 上 "+branch+" 只有这一个 PR，作者是 B、进 main、正文写着这个 Issue；PR 接口只收到一次 POST，是 B 的令牌。组织的 Index 的 Ticket 收到交付：面板上的交付就是这个 PR", err,
		fmt.Sprintf("PR #%d %s（作者 %s）；%s", pull.Number, pull.HTMLURL, pull.User.Login, pullCalls))
	if err != nil {
		return
	}
	decisions := func() []map[string]any {
		var out []map[string]any
		b, _ := os.ReadFile(filepath.Join(cfg.DataDir, "logs", "decisions.jsonl"))
		for _, line := range strings.Split(string(b), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["kind"] == "code.publish" && m["issue"] == issueID {
				out = append(out, m)
			}
		}
		return out
	}
	if ds := decisions(); len(ds) != 1 || ds[0]["outcome"] != "pushed" || ds[0]["sessionId"] == nil || ds[0]["remoteBranch"] != branch {
		err = fmt.Errorf("decisions.jsonl holds %v for the Issue", ds)
	}
	r.step("decisions.jsonl 记下这次推送：推到 "+branch+"、授权、所属会话", err, fmt.Sprintf("%v", decisions()))
	if err != nil {
		return
	}

	// Cloister claims the plugin's pull request by its branch.
	var first orgIssueView
	err = waitFor(func() bool {
		first = issue()
		return len(first.Deliveries) == 1 && first.Issue.State == "review"
	}, 60*time.Second)
	if err == nil && (first.Deliveries[0].Reference.PR != pull.Number || first.Deliveries[0].Reference.SHA != head1) {
		err = fmt.Errorf("delivery round 1 is %+v, want PR %d at %s", first.Deliveries[0], pull.Number, head1)
	}
	r.step("连廊按分支认领插件开的 PR（webhook）：建第 1 轮交付单，Issue 进入评审", err, fmt.Sprintf("PR #%d %s；%+v", pull.Number, pull.HTMLURL, first.Deliveries))
	if err != nil {
		return
	}
	ticket := first.Issue.TicketID

	// A requests changes: the same Ticket, the same card, the same branch.
	_, err = gitea(http.MethodPost, fmt.Sprintf("/_e2e/pulls/%d/reviews", pull.Number), map[string]any{"user": "alice", "state": "REQUEST_CHANGES", "body": "请改成「你好，世界」"}, nil)
	var second orgIssueView
	var head2 string
	if err == nil {
		err = waitFor(func() bool {
			out, gerr := remoteGit("show", "refs/heads/"+branch+":greet.go")
			if gerr != nil || !strings.Contains(out, "你好，世界") {
				return false
			}
			head2, _ = remoteGit("rev-parse", "refs/heads/"+branch)
			second = issue()
			return len(second.Deliveries) == 2
		}, 6*time.Minute)
	}
	if err == nil {
		switch cs := cards(); {
		case len(cs) != 1 || cs[0].ID != card.ID:
			err = fmt.Errorf("the board holds %+v for the Issue, want the one card %s", cs, card.ID)
		case second.Issue.TicketID != ticket:
			err = fmt.Errorf("the Issue moved to ticket %s from %s", second.Issue.TicketID, ticket)
		case second.Deliveries[1].Round != 2 || second.Deliveries[1].Reference.SHA != head2 || second.Deliveries[1].Generation != first.Deliveries[0].Generation:
			err = fmt.Errorf("delivery round 2 is %+v, want head %s in the same generation", second.Deliveries[1], head2)
		}
	}
	if err == nil {
		if base, _ := remoteGit("merge-base", "--is-ancestor", head1, head2); base != "" {
			err = fmt.Errorf("the rework is not a fast-forward of %s: %s", head1, base)
		}
	}
	r.step("A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单", err, fmt.Sprintf("ticket %s；head %s → %s；%+v", ticket, head1, head2, second.Deliveries))
	if err != nil {
		return
	}
	if ds := decisions(); len(ds) != 2 || ds[1]["update"] != true || ds[1]["outcome"] != "pushed" {
		err = fmt.Errorf("decisions.jsonl holds %v for the Issue, want the push and the rework's", ds)
	}
	r.step("decisions.jsonl 记下返工的推送（沿用开工的授权）", err, "")
	if err != nil {
		return
	}
	// The rework's push kept the pull request: still the one, and no second POST.
	again, againCalls, err := rig.pluginPull(t, startedAt, branch, issueID)
	if err == nil && (again.Number != pull.Number || again.Head.Sha != head2) {
		err = fmt.Errorf("after the rework the pull request is #%d at %s, want #%d at %s", again.Number, again.Head.Sha, pull.Number, head2)
	}
	r.step("返工推送沿用同一个 PR：替身 Gitea 上这个分支仍只有 PR #"+fmt.Sprint(pull.Number)+"，head 是返工的提交，PR 接口仍只收到那一次 POST", err, againCalls)
	if err != nil {
		return
	}

	// S5: the lead's conversation in Cloister's session repository.
	detail, err := rig.issueSessions(issueID, pull.Number)
	r.step("主理的会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact", err, detail)
	if err != nil {
		return
	}

	// The capture: what the executors sent the gateway carried the gateway
	// token, never an org_token (a JWT) or the plugin's refresh token.
	executor, tokens, err := rig.gatewayOnly(func(body string) bool {
		return strings.Contains(body, "/poteto-mode") || strings.Contains(body, "阶段：")
	})
	r.step("抓包：主理发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌", err,
		fmt.Sprintf("执行者请求 %d 个，令牌 %d 种", executor, tokens))
	if err != nil {
		return
	}

	// pstack in the organisation workspace (ADR 0011 决定 7): the lead's
	// brief went out with poteto-mode loaded, though pstack's profiles are
	// personal only.
	loaded := 0
	for _, c := range capture.all() {
		if strings.Contains(c.Body, "/poteto-mode") && strings.Contains(c.Body, `<skill_content name=\"poteto-mode\">`) {
			loaded++
		}
	}
	if loaded == 0 {
		err = errors.New("the lead's /poteto-mode reached the model without poteto-mode's SKILL.md")
	}
	r.step("组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型", err, fmt.Sprintf("带技能全文的请求 %d 个", loaded))
	if err != nil {
		return
	}

	// The bot's conversation reviews the pull request without Gitea
	// (2026-12-21): its diff, then the merge, both through the cloister
	// plugin with B's own Gitea credential, never the project reader's;
	// Cloister completes the Issue from the merge's webhook.
	list, _ := a.OrgBoard.List()
	var project = func() *board.Project {
		for _, c := range list {
			if c.ID == card.ID {
				return c.Project
			}
		}
		return nil
	}()
	reviewFrom := len(giteaRequests(t, cloud["CLOISTER_E2E_GITEA"]))
	got, err := a.OrgCodeReview(ctx, project, app.OrgReviewDiff, "")
	switch {
	case err != nil:
	case !got.OK || got.Number != pull.Number || got.Head != head2 || got.Truncated:
		err = fmt.Errorf("the diff answer is %+v, want PR #%d at %s", got, pull.Number, head2)
	case !strings.Contains(got.Diff, "+++ b/greet.go") || !strings.Contains(got.Diff, "你好，世界"):
		err = fmt.Errorf("the diff is %q, want greet.go's change to 你好，世界", got.Diff)
	}
	r.step("对话里「看改动」：连廊插件用 B 的 Gitea 令牌读 PR #"+fmt.Sprint(pull.Number)+" 的差异，是第 2 轮 head 的、有 greet.go 改成「你好，世界」", err, fmt.Sprintf("%d 字节", len(got.Diff)))
	if err != nil {
		return
	}
	merged, err := a.OrgCodeReview(ctx, project, app.OrgReviewMerge, "")
	var done orgIssueView
	if err == nil && (!merged.OK || merged.State != "merged") {
		err = fmt.Errorf("the merge answer is %+v", merged)
	}
	if err == nil {
		err = waitFor(func() bool {
			done = issue()
			return done.Issue.State == "completed" && len(done.Deliveries) == 2 && done.Deliveries[1].State == "merged"
		}, 60*time.Second)
	}
	if err == nil {
		if main, _ := remoteGit("show", "refs/heads/main:greet.go"); !strings.Contains(main, "你好，世界") {
			err = fmt.Errorf("main's greet.go after the merge is %q", main)
		}
	}
	var calls []string
	for _, q := range giteaRequests(t, cloud["CLOISTER_E2E_GITEA"])[reviewFrom:] {
		if !strings.Contains(q.Path, fmt.Sprintf("/pulls/%d", pull.Number)) || (!strings.HasSuffix(q.Path, ".diff") && !strings.HasSuffix(q.Path, "/merge")) {
			continue
		}
		calls = append(calls, fmt.Sprintf("%s %s %s/%s %d", q.Method, q.Path, q.User, q.By, q.Status))
		if err == nil && (q.Auth || q.User != rig.bLogin || q.By != "token" || q.Status != http.StatusOK) {
			err = fmt.Errorf("%s %s went as %q with %s (reader token %v), status %d; want B's own token", q.Method, q.Path, q.User, q.By, q.Auth, q.Status)
		}
	}
	if err == nil && len(calls) != 2 {
		err = fmt.Errorf("the stand-in Gitea took %v, want the one diff GET and the one merge POST", calls)
	}
	r.step("对话里「合并」：连廊插件用 B 的 Gitea 令牌合并这个 PR，main 上有了修改；连廊收到 webhook 把 Issue 记为完成、第 2 轮交付单为 merged", err,
		fmt.Sprintf("%s；Issue %s；%s", strings.Join(calls, "；"), done.Issue.State, merged.State))
}

// giteaRequest is one request the stand-in Gitea took (GET /_e2e/state):
// Auth when it bore the project reader's token, User the member whose Basic
// credentials it bore.
type giteaRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Auth   bool   `json:"auth"`
	User   string `json:"user"`
	By     string `json:"by"` // password, token or oauth
}

func giteaRequests(t *testing.T, giteaURL string) []giteaRequest {
	var state struct {
		Requests []giteaRequest `json:"requests"`
	}
	if _, err := adminCall(http.MethodGet, giteaURL+"/_e2e/state", "", nil, &state); err != nil {
		t.Logf("stand-in Gitea state: %v", err)
	}
	return state.Requests
}

// memberForge is the Gitea login and token the cloister plugin keeps for
// this device (<data dir>/cloister/state.json).
func memberForge(dataDir string) (login, token string) {
	var st struct {
		Forge *struct {
			Login string `json:"login"`
			Token string `json:"token"`
		} `json:"forge"`
	}
	b, err := os.ReadFile(filepath.Join(dataDir, "cloister", "state.json"))
	if err != nil || json.Unmarshal(b, &st) != nil || st.Forge == nil {
		return "", ""
	}
	return st.Forge.Login, st.Forge.Token
}

// noCredential says which of texts holds the member's Gitea token or its
// Basic form, or git's extraHeader setting.
func noCredential(login string, tokens []string, texts map[string]string) error {
	for name, text := range texts {
		if strings.Contains(strings.ToLower(text), "extraheader") {
			return fmt.Errorf("%s holds an http.extraHeader", name)
		}
		for _, token := range tokens {
			if strings.Contains(text, token) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(login+":"+token))) {
				return fmt.Errorf("%s holds B's Gitea token", name)
			}
		}
	}
	return nil
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

type boardCardView struct {
	ID, Assignee, WorkspaceID, State string
	Generation                       int
}
