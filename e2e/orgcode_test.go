//go:build e2e

// C5 (ADR 0011) and S5 (ADR 0013): an organisation's code Issue, end to
// end, on a real Alcove core with the real daily and cloister plugins, a
// real Cloister (with its stand-in Gitea: e2e/serve.ts CLOISTER_E2E_GITEA=1)
// and a real Gatehouse. Member A (the creator, enrolled by serve.ts) assigns
// a code Issue on acme/app to member B, who joins here. B's organisation
// Index takes it, proposes a plan for it (its executor: 编码（组织）) and it
// waits on the task panel (待确认) with the plan in the organisation chat
// (方案待审核, 通过并开工/退回待分派); B approves it; nothing runs before
// that. Then the Index hands the Issue to
// the coding bot's organisation instance as a card placed in B's clone of
// acme/app; the lead plans, implements and is reviewed; Alcove commits and
// the cloister plugin pushes issue-<id> with B's own git (no credential of
// the organisation's); B opens the pull request on the compare page and
// Cloister claims it by the branch; A requests changes; the same Ticket and
// the same card take the rework and push it to the same branch.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - something is pushed before 开工: the branch must not exist and no card
//     may be on the board until the panel's start;
//   - the push goes without B's own credentials or with something of the
//     organisation's: the stand-in Gitea refuses an anonymous push (401)
//     and records whose Basic credentials each push bore; every push it
//     took must be bob's (B's git credential helper, which only the
//     cloister plugin's git reads), and the lead and reviewer's model
//     traffic, captured in front of the gateway, must carry the gateway
//     token only: no org_token (a JWT), not the plugin's refresh token,
//     not B's git password;
//   - the rework starts a new card or Ticket, or pushes a new branch: the
//     board keeps one card for the Issue, the Issue its ticket, and the
//     second round of the delivery is on the same branch with the new head;
//   - the Index's report of the push is only text: the panel row's
//     deliverable must be the compare page of issue-<id>;
//   - the lead in the organisation workspace works without pstack (its
//     plugin is for personal workspaces only): the real @precinct/pstack
//     is installed, and the lead's first brief must reach the model with
//     poteto-mode's SKILL.md loaded, not as a bare `/poteto-mode`;
//   - the conversations reach Cloister without the Issue: both the lead's
//     and a reviewer's sessions must be listed under the Issue, as
//     code-owner and code-review, and the lead's must hold the push's
//     approval (answered in Alcove) and the pull request as an artifact.
//
// e2e/org.sh starts the cloud with CLOISTER_E2E_GITEA=1 for this test.
// Writes e2e/report/org-code.md.
package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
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

// orgCodeCloud is the cloud e2e/org.sh starts with its stand-in Gitea
// (CLOISTER_E2E_GITEA=1), and the precinct-pstack checkout; the test is
// skipped without them.
func orgCodeCloud(t *testing.T) (map[string]string, string) {
	t.Helper()
	cloud := map[string]string{}
	for _, k := range []string{"CLOISTER_E2E_ACCESS", "CLOISTER_E2E_BOT", "CLOISTER_E2E_SYNC", "CLOISTER_E2E_ADMIN", "CLOISTER_E2E_GATEWAY_SECRET",
		"CLOISTER_E2E_PROJECT", "CLOISTER_E2E_GITEA", "CLOISTER_E2E_REPO", "CLOISTER_E2E_REPO_DIR", "CLOISTER_E2E_APP_PROJECT",
		"CLOISTER_E2E_CREATOR_ID", "CLOISTER_E2E_MEMBER_ID",
		"ALCOVE_E2E_GATEHOUSE", "ALCOVE_E2E_GATEHOUSE_CLOISTER", "ALCOVE_E2E_GATEWAY_LISTEN", "DOVETAIL_DAILY_TGZ", "DOVETAIL_CLOISTER_TGZ"} {
		if cloud[k] = os.Getenv(k); cloud[k] == "" {
			t.Skipf("set %s (e2e/org.sh starts the cloud with CLOISTER_E2E_GITEA=1 and sets all of them)", k)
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
	// memberPW is B's own git password at the stand-in Gitea.
	memberPW string
	closers  []func()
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
// fetched anonymously over HTTP as any reader would: with
// ALCOVE_E2E_SANDBOX=1 the cloud is root's and so is the bare repository
// on disk, which this test cannot enter.
func (g *orgCodeRig) remoteGit(args ...string) (string, error) {
	remoteView := filepath.Join(g.work, "remote-view")
	if _, err := os.Stat(remoteView); err != nil {
		if _, err := g.git(g.work, "init", "-q", "--bare", remoteView); err != nil {
			return "", err
		}
	}
	if _, err := g.git(remoteView, "fetch", "-q", "--prune", g.cloud["CLOISTER_E2E_GITEA"]+"/"+g.cloud["CLOISTER_E2E_REPO"]+".git", "+refs/heads/*:refs/heads/*"); err != nil {
		return "", err
	}
	return g.git(remoteView, args...)
}

func (g *orgCodeRig) gitea(method, path string, body any, out any) (int, error) {
	return adminCall(method, g.cloud["CLOISTER_E2E_GITEA"]+path, "", body, out)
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

// issueSessions waits for the Issue's conversations in Cloister's session
// repository (ADR 0013 S5): a lead's (code-owner) holding both pushes'
// approvals, answered in Alcove, and pull request pr as an artifact, and a
// reviewer's (code-review). It returns what it saw.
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
		if !kinds["code-owner"] || !kinds["code-review"] {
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
// token, B's git password or one of secrets. It returns how many there were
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
		case strings.Contains(c.Body, g.memberPW):
			err = errors.New("an executor's request carried B's git password")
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

// startOrgCode brings B's device up, each stage a step of r: the gateway
// behind its recorder, Alcove, the plugins, B joining the organisation,
// and B's clone of acme/app as its code workspace. It returns the rig with
// ok false when a stage failed (the rig still needs closing).
func startOrgCode(t *testing.T, r *report, work string, cloud map[string]string, pstackCheckout string, provider *fakeopenai.Server) (*orgCodeRig, bool) {
	ctx := context.Background()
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
	// B's own git credentials for the organisation's Gitea, as a member's
	// git keeps them (a credential helper in the global config): the
	// cloister plugin's push uses them; nothing of the organisation's does.
	var memberPW struct {
		Bob string `json:"bob"`
	}
	if _, err = adminCall(http.MethodGet, giteaURL+"/_e2e/credentials", "", nil, &memberPW); err != nil || memberPW.Bob == "" {
		r.step("替身 Gitea 给出 B 的 git 密码", fmt.Errorf("%v (empty: %t)", err, memberPW.Bob == ""), "")
		return g, false
	}
	g.memberPW = memberPW.Bob
	gu, _ := url.Parse(giteaURL)
	gu.User = url.UserPassword("bob", memberPW.Bob)
	credFile, gitConfig := filepath.Join(work, "git-credentials"), filepath.Join(work, "gitconfig")
	os.WriteFile(credFile, []byte(gu.String()+"\n"), 0o600)
	os.WriteFile(gitConfig, []byte("[credential]\n\thelper = store --file="+credFile+"\n"), 0o600)
	a.Sidecars.Env = append(a.Sidecars.Env,
		"GIT_CONFIG_GLOBAL="+gitConfig,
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

	// B's clone of acme/app becomes the repository's code workspace here.
	clone := filepath.Join(work, "app")
	_, err = g.git(work, "clone", "-q", giteaURL+"/"+repoName+".git", clone)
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
	r := &report{t: t, title: "C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌", file: "org-code.md"}
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s · %s · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · %s", runtime.GOOS, runtime.GOARCH,
			filepath.Base(cloud["DOVETAIL_DAILY_TGZ"]), filepath.Base(cloud["DOVETAIL_CLOISTER_TGZ"]), time.Now().UTC().Format(time.RFC3339)), true)
	}()

	// The lead and the reviewer edit B's worktree; the test finds it.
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
	// The executors: the lead plans, implements, takes the review's rework;
	// the reviewer passes it.
	provider.Answer = func(msgs []fakeopenai.Message) (string, bool) {
		first, last := userTexts(msgs)
		if !isBrief(first) || !isBrief(last) {
			return "好", true
		}
		briefsMu.Lock()
		briefs = append(briefs, last)
		briefsMu.Unlock()
		switch {
		case strings.Contains(last, "你是独立审查者"):
			return "阶段：独立审查 · 结论：PASS\n问题：无", true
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
	remoteGit, gitea := rig.remoteGit, rig.gitea
	creator := func() string { return rig.creator(t) }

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
		var state struct {
			Requests []struct {
				Method string `json:"method"`
				Path   string `json:"path"`
				Status int    `json:"status"`
				User   string `json:"user"`
			} `json:"requests"`
		}
		gitea(http.MethodGet, "/_e2e/state", nil, &state)
		// The stand-in refuses an anonymous push (401, as Gitea does); git
		// then asks B's credential helper. Every push it took is bob's.
		taken := 0
		for _, q := range state.Requests {
			if !strings.Contains(q.Path, "git-receive-pack") {
				continue
			}
			receive = append(receive, fmt.Sprintf("%s %s %d user=%q", q.Method, q.Path, q.Status, q.User))
			if q.Status < 300 {
				taken++
				if q.User != "bob" {
					err = fmt.Errorf("a push the stand-in Gitea took was not B's (bob): %q", q.User)
				}
			}
		}
		if err == nil && taken == 0 {
			err = errors.New("the stand-in Gitea took no git-receive-pack for the push")
		}
	}
	r.step("计划 → 实现 → 审查通过后推到 "+branch+"：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob）", err, fmt.Sprintf("head %s；%s", head1, strings.Join(receive, "；")))
	if err != nil {
		return
	}
	var compare string
	err = waitFor(func() bool {
		findRow()
		if row.Deliverable != nil && strings.Contains(row.Deliverable.URL, "/compare/") && strings.HasSuffix(row.Deliverable.URL, branch) {
			compare = row.Deliverable.URL
			return true
		}
		return false
	}, 90*time.Second)
	r.step("组织的 Index 的 Ticket 收到交付：面板上的交付是 "+branch+" 的 compare 页", err, compare)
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

	// B opens the pull request on the compare page; Cloister claims it.
	var opened struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Webhook struct {
			Status int `json:"status"`
		} `json:"webhook"`
	}
	_, err = gitea(http.MethodPost, "/_e2e/pulls", map[string]any{"head": branch, "title": "让 Greet 说你好", "body": "Issue " + issueID, "user": "bob"}, &opened)
	var first orgIssueView
	if err == nil {
		err = waitFor(func() bool {
			first = issue()
			return len(first.Deliveries) == 1 && first.Issue.State == "review"
		}, 60*time.Second)
	}
	if err == nil && (first.Deliveries[0].Reference.PR != opened.Number || first.Deliveries[0].Reference.SHA != head1) {
		err = fmt.Errorf("delivery round 1 is %+v, want PR %d at %s", first.Deliveries[0], opened.Number, head1)
	}
	r.step("B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审", err, fmt.Sprintf("PR #%d %s；%+v", opened.Number, opened.HTMLURL, first.Deliveries))
	if err != nil {
		return
	}
	ticket := first.Issue.TicketID

	// A requests changes: the same Ticket, the same card, the same branch.
	_, err = gitea(http.MethodPost, fmt.Sprintf("/_e2e/pulls/%d/reviews", opened.Number), map[string]any{"user": "alice", "state": "REQUEST_CHANGES", "body": "请改成「你好，世界」"}, nil)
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

	// S5: the lead's and the reviewer's conversations in Cloister's session repository.
	detail, err := rig.issueSessions(issueID, opened.Number)
	r.step("主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact", err, detail)
	if err != nil {
		return
	}

	// The capture: what the executors sent the gateway carried the gateway
	// token, never an org_token (a JWT) or the plugin's refresh token.
	executor, tokens, err := rig.gatewayOnly(func(body string) bool {
		return strings.Contains(body, "/poteto-mode") || strings.Contains(body, "你是独立审查者") || strings.Contains(body, "阶段：")
	})
	r.step("抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码", err,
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
}

type boardCardView struct {
	ID, Assignee, WorkspaceID, State string
	Generation                       int
}
