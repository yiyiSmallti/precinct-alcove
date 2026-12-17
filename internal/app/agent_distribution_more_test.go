package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentRow(t *testing.T, a *App, client, server string) AgentMCP {
	t.Helper()
	rows, err := a.ScanAgentMCP(server)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Target.Name == client {
			return r
		}
	}
	t.Fatal("no client " + client)
	return AgentMCP{}
}

// An entry written before Alcove moved still belongs to it: it can be
// repaired, keeping what the user added, and then taken back.
func TestAgentMCPRepairAfterMove(t *testing.T) {
	a := distributionApp(t)
	if err := a.SaveMCPServer(MCPServer{Name: "demo", Command: "echo"}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []string{"Claude", "Codex", "OpenCode"} {
		t.Run(client, func(t *testing.T) {
			r := agentRow(t, a, client, "demo")
			other := `{"mcpServers":{"old":{"command":"old"}}}`
			if client == "Codex" {
				other = "[mcp_servers.old]\ncommand = 'old'\n"
			}
			putDistributionFile(t, r.Target.Config, other)
			if _, err := a.PublishAgentMCP(r); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(r.Target.Config)
			moved := strings.ReplaceAll(string(b), strings.Trim(fmt.Sprintf("%q", exe), `"`), "/gone/alcove")
			if client == "Codex" {
				moved = strings.ReplaceAll(moved, "[mcp_servers.demo]\n", "[mcp_servers.demo]\nstartup_timeout_sec = 40\n") +
					"\n# about the next one\n[mcp_servers.last]\ncommand = 'last'\n"
			}
			if moved == string(b) {
				t.Fatal("the test did not move Alcove")
			}
			putDistributionFile(t, r.Target.Config, moved)
			if r = agentRow(t, a, client, "demo"); !r.Stale || r.Published || r.Problem != "" {
				t.Fatalf("%+v", r)
			}
			if err := a.DeleteMCPServer("demo"); err == nil {
				t.Fatal("deleted a server a client still starts")
			}
			if _, err := a.PublishAgentMCP(r); err != nil {
				t.Fatal(err)
			}
			b, _ = os.ReadFile(r.Target.Config)
			if client == "Codex" && !bytes.Contains(b, []byte("startup_timeout_sec = 40")) {
				t.Fatal("dropped the user's setting")
			}
			if r = agentRow(t, a, client, "demo"); !r.Published {
				t.Fatalf("%+v\n%s", r, b)
			}
			if _, err := a.PublishAgentMCP(r); err != nil {
				t.Fatal(err)
			}
			b, _ = os.ReadFile(r.Target.Config)
			if bytes.Contains(b, []byte("demo")) || !bytes.Contains(b, []byte("old")) {
				t.Fatal(string(b))
			}
			if client == "Codex" && !bytes.Contains(b, []byte("# about the next one\n[mcp_servers.last]")) {
				t.Fatal("lost a comment", string(b))
			}
		})
	}
}

func TestAgentConfigKeepsLinkAndMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege")
	}
	a := distributionApp(t)
	if err := a.SaveMCPServer(MCPServer{Name: "demo", Command: "echo"}); err != nil {
		t.Fatal(err)
	}
	r := agentRow(t, a, "Cursor", "demo")
	real := filepath.Join(t.TempDir(), "dotfiles", "mcp.json")
	putDistributionFile(t, real, "") // some clients leave an empty file
	if err := os.Chmod(real, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.Target.Config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, r.Target.Config); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PublishAgentMCP(r); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(r.Target.Config); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("replaced the link", err)
	}
	fi, err := os.Stat(real)
	if err != nil || fi.Mode().Perm() != 0644 {
		t.Fatal("mode changed", fi.Mode(), err)
	}
	if !agentRow(t, a, "Cursor", "demo").Published {
		t.Fatal("not written")
	}
}

func TestAgentServerRefusals(t *testing.T) {
	for _, c := range []struct {
		client, raw string
		want        error // nil: imported
	}{
		{"Claude", `{"command":"npx","args":["x","--api-key","abc"]}`, nil},
		{"Claude", `{"type":"streamable-http","url":"http://10.0.0.2/mcp"}`, nil},
		{"Claude", `{"command":"x","disabled":true}`, errAgentOff},
		{"Claude", `{"command":"x","env":{"A":"${HOME}"}}`, errAgentLimits},
		{"Claude", `{"command":"x","env":{"A":"$plain"}}`, nil},
		{"Gemini", `{"command":"x","env":{"A":"$HOME"}}`, errAgentLimits},
		{"Gemini", `{"httpUrl":"https://example.org/mcp","trust":true}`, nil},
		{"Pi", `{"url":"https://example.org/mcp","headers":{"A":"!secret"}}`, errAgentLimits},
		{"Codex", `{"url":"https://example.org/mcp","bearer_token_env_var":"T"}`, errAgentLimits},
	} {
		var raw any
		if err := json.Unmarshal([]byte(c.raw), &raw); err != nil {
			t.Fatal(err)
		}
		if _, err := agentServer(c.client, "demo", raw); err != c.want {
			t.Errorf("%s %s: %v", c.client, c.raw, err)
		}
	}
	if _, err := agentServer("Gemini", "demo", map[string]any{"url": "https://example.org/sse"}); err == nil {
		t.Error("took Gemini's SSE url for streamable HTTP")
	}
	if got := maskSecrets("npx x --api-key abc --port 1 https://u:p@h/?token=q"); strings.Contains(got, "abc") || strings.Contains(got, "u:p") || strings.Contains(got, "=q") || !strings.Contains(got, "--port 1") {
		t.Error(got)
	}
}

// bridgeClient drives a bridge as a client would, one line at a time.
type bridgeClient struct {
	in    *io.PipeWriter
	lines chan string
	done  chan error
}

func startBridge(t *testing.T, a *App, v MCPServer) *bridgeClient {
	t.Helper()
	if _, err := a.PublishAgentMCP(agentRow(t, a, "Claude", v.Name)); err != nil {
		t.Fatal(err)
	}
	f, err := a.readMCPFile()
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	b := &bridgeClient{in: inW, lines: make(chan string, 20), done: make(chan error, 1)}
	go func() {
		err := a.runBridge(context.Background(), f.Servers[0].BridgeID, inR, outW)
		outW.Close()
		b.done <- err
	}()
	go func() {
		d := json.NewDecoder(outR)
		for {
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				return
			}
			b.lines <- string(raw)
		}
	}()
	return b
}

func (b *bridgeClient) say(line string) { fmt.Fprintln(b.in, line) }

func (b *bridgeClient) expect(t *testing.T, want string) string {
	t.Helper()
	select {
	case line := <-b.lines:
		if !strings.Contains(line, want) {
			t.Fatalf("got %s, want %s", line, want)
		}
		return line
	case <-time.After(10 * time.Second):
		t.Fatalf("no answer, want %s", want)
	}
	return ""
}

// A failed call answers with an error, a slow call does not hold up the
// next, progress reaches the client, and a lost session is opened again.
func TestMCPBridgeSession(t *testing.T) {
	a := distributionApp(t)
	var mu sync.Mutex
	sessions, closed := 0, false
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		current := fmt.Sprintf("s%d", sessions)
		mu.Unlock()
		switch r.Method {
		case "GET":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		case "DELETE":
			mu.Lock()
			closed = true
			mu.Unlock()
			return
		}
		var req struct {
			ID     json.RawMessage
			Method string
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "initialize" {
			mu.Lock()
			sessions++
			current = fmt.Sprintf("s%d", sessions)
			mu.Unlock()
			w.Header().Set("Mcp-Session-Id", current)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18"}}`, req.ID)
			return
		}
		if r.Header.Get("Mcp-Session-Id") != current {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("MCP-Protocol-Version") != "2025-06-18" {
			t.Error("no protocol version on", req.Method)
		}
		switch req.Method {
		case "slow":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			w.(http.Flusher).Flush()
			<-release
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\ndata: \"id\":%s,\"result\":{\"slow\":true}}\n\n", req.ID)
		case "broken":
			w.WriteHeader(500)
		case "quick":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"quick":true}}`, req.ID)
		default:
			w.WriteHeader(202)
		}
	}))
	defer srv.Close()
	v := MCPServer{Name: "remote", Type: MCPHTTP, URL: srv.URL}
	if err := a.SaveMCPServer(v); err != nil {
		t.Fatal(err)
	}
	b := startBridge(t, a, v)
	b.say(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	b.expect(t, "protocolVersion")
	b.say(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	b.expect(t, "list_changed")
	b.say(`{"jsonrpc":"2.0","id":"a","method":"slow"}`)
	b.expect(t, "progress")
	b.say(`{"jsonrpc":"2.0","id":2,"method":"broken"}`)
	b.expect(t, "HTTP 500")
	close(release)
	b.expect(t, `"slow":true`)
	mu.Lock()
	sessions++ // the server restarted
	mu.Unlock()
	b.say(`{"jsonrpc":"2.0","id":3,"method":"quick"}`)
	if line := b.expect(t, `"quick":true`); !strings.Contains(line, `"id":3`) {
		t.Fatal(line)
	}
	b.in.Close()
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not end with its client")
	}
	mu.Lock()
	defer mu.Unlock()
	if !closed {
		t.Error("left the session open")
	}
}

// Windows limits one credential to 2560 bytes.
type smallSecrets struct{ *memSecrets }

func (s smallSecrets) Set(key string, v []byte) error {
	if len(v) > 2560 {
		return fmt.Errorf("too large")
	}
	return s.memSecrets.Set(key, v)
}

func TestMCPGrantSizesAndRefresh(t *testing.T) {
	a := distributionApp(t)
	mem := &memSecrets{m: map[string][]byte{}}
	a.cfg.Secrets = smallSecrets{mem}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"access_token":"fresh","refresh_token":"r2"}`)
	}))
	defer srv.Close()
	v := MCPServer{Name: "x", Type: MCPHTTP, URL: "https://example.org", BridgeID: "B", OAuth: true}
	g := mcpGrant{Access: strings.Repeat("token", 1500), Refresh: "r1", Endpoint: srv.URL, Client: "c"}
	if err := a.saveGrant(v, g); err != nil {
		t.Fatal(err)
	}
	got, err := a.loadGrant(v)
	if err != nil || !reflect.DeepEqual(got, g) {
		t.Fatal("long grant changed", err)
	}
	ctx := context.Background()
	if token, err := a.oauthAccess(ctx, v, ""); err != nil || token != g.Access || calls != 0 {
		t.Fatal("renewed a good token", err)
	}
	// The server turned the token down before its time.
	if token, err := a.oauthAccess(ctx, v, g.Access); err != nil || token != "fresh" || calls != 1 {
		t.Fatal(token, err, calls)
	}
	// A second bridge that still holds the old token takes the new one.
	if token, err := a.oauthAccess(ctx, v, g.Access); err != nil || token != "fresh" || calls != 1 {
		t.Fatal(token, err, calls)
	}
	if len(mem.m) != 1 {
		t.Fatal("left parts of the old grant behind", len(mem.m))
	}
	a.clearOAuth(v)
	if len(mem.m) != 0 {
		t.Fatal("left a grant behind")
	}
}

func TestSkillRepoPartsUpdatesAndRemoval(t *testing.T) {
	a := distributionApp(t)
	repo := t.TempDir()
	commit := func() {
		t.Helper()
		for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "test"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatal(string(b), err)
			}
		}
	}
	put := func(name, text string) {
		putDistributionFile(t, filepath.Join(repo, name, "SKILL.md"), "---\nname: "+name+"\n---\n"+text)
	}
	put("one", "1")
	put("two", "1")
	put("Bad Name", "1")
	commit()
	ctx := context.Background()
	list, note, err := GitSkillBundles(ctx, repo)
	if err != nil || len(list) != 2 || !strings.Contains(note, "Bad Name") {
		t.Fatal(list, note, err)
	}
	targets, _ := a.AgentTargets()
	for _, b := range list {
		if _, err := a.InstallAgentSkill(b, targets[0], nil); err != nil {
			t.Fatal(err)
		}
	}
	put("two", "2")
	commit()
	rows, err := a.ScanAgentSkills()
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	found, err := CheckSkillUpdates(ctx, rows)
	if err != nil || len(found) != 1 || found[rows[1].Skill.Dir] == nil {
		t.Fatal(found, err)
	}
	gone := rows[0]
	if err := a.RemoveAgentSkill(gone); err != nil {
		t.Fatal(err)
	}
	if dirExists(gone.Skill.Dir) || fileExists(a.receiptPath(gone.Skill.Dir)) {
		t.Fatal("still there")
	}
	if !fileExists(filepath.Join(a.Layout.Root, "trash", "one", "SKILL.md")) {
		t.Fatal("not in the trash")
	}
	outside := rows[1]
	outside.Skill.Dir = filepath.Join(repo, "two")
	if err := a.RemoveAgentSkill(outside); err == nil {
		t.Fatal("removed a folder outside the client")
	}
}

func TestMCPCatalogEntries(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range MCPCatalog {
		if seen[e.Name] || !mcpNameRe.MatchString(e.Name) || e.Title == "" || e.Line == "" || e.Category == "" {
			t.Errorf("%+v", e)
		}
		seen[e.Name] = true
		urls := []string{e.URL}
		for _, site := range e.Sites {
			urls = append(urls, site.URL)
		}
		for _, u := range urls {
			if !strings.HasPrefix(u, "https://") || !validMCPAddress(u) {
				t.Error(u)
			}
		}
	}
}
