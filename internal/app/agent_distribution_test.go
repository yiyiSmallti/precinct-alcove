package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func distributionApp(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, key := range strings.Fields("XDG_CONFIG_HOME CLAUDE_CONFIG_DIR CODEX_HOME CURSOR_CONFIG_DIR OPENCODE_CONFIG_DIR OPENCODE_CONFIG PI_CODING_AGENT_DIR COPILOT_HOME GROK_HOME FACTORY_HOME_OVERRIDE") {
		t.Setenv(key, "")
	}
	return newSkillsApp(t)
}

func putDistributionFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentMCPRoundTrip(t *testing.T) {
	a := distributionApp(t)
	if err := a.SaveMCPServer(MCPServer{Name: "demo", Command: "echo", Env: []MCPVar{{Key: "TOKEN", Value: "top-secret"}}}); err != nil {
		t.Fatal(err)
	}
	rows, err := a.ScanAgentMCP("demo")
	if err != nil || len(rows) < 7 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		t.Run(r.Target.Name, func(t *testing.T) {
			path := r.Target.Config
			raw := `{"unknown":12345678901234567890,"mcpServers":{"old":{"command":"old"}}}`
			if strings.HasSuffix(path, "toml") {
				raw = "# keep\n[other]\nx = 123\n[mcp_servers.old]\ncommand = 'old'\n"
			}
			if r.Target.Name == "Amp" {
				raw = strings.Replace(raw, "mcpServers", "amp.mcpServers", 1)
			}
			if r.Target.Name == "OpenCode" {
				raw = `{/* keep */"mcp":{"servers":{"old":{"type":"local","command":["old"]},}}}`
			}
			putDistributionFile(t, path, raw)
			backup, err := a.PublishAgentMCP(r)
			if err != nil {
				t.Fatal(err)
			}
			orig, err := os.ReadFile(backup)
			if err != nil || string(orig) != raw {
				t.Fatal("backup", err)
			}
			c, err := readAgentConfig(r.Target)
			if err != nil || c.servers["old"] == nil || !bytes.Contains(c.raw, []byte(MCPBridgeFlag)) || bytes.Contains(c.raw, []byte("top-secret")) {
				t.Fatalf("%s %v", c.raw, err)
			}
			r.Published = true
			changed := strings.Replace(string(c.raw), MCPBridgeFlag, "edited", 1)
			putDistributionFile(t, path, changed)
			if _, err = a.PublishAgentMCP(r); err == nil {
				t.Fatal("removed edited entry")
			}
			putDistributionFile(t, path, string(c.raw))
			if _, err = a.PublishAgentMCP(r); err != nil {
				t.Fatal(err)
			}
			c, err = readAgentConfig(r.Target)
			if err != nil || c.servers["demo"] != nil || c.servers["old"] == nil {
				t.Fatal(string(c.raw), err)
			}
			if strings.Contains(raw, "keep") && !bytes.Contains(c.raw, []byte("keep")) {
				t.Fatal("lost comment")
			}
		})
	}
}

func TestAgentMCPImport(t *testing.T) {
	a := distributionApp(t)
	targets, _ := a.AgentTargets()
	putDistributionFile(t, targets[0].Config, `{"mcpServers":{"Shop":{"command":"local","env":{"PASS":"private"}},"restricted":{"command":"other","tools":["read"]}}}`)
	putDistributionFile(t, targets[1].Config, "[mcp_servers.shop]\nurl='https://example.org/mcp'\n[mcp_servers.shop.http_headers]\nX='hidden'\n")
	rows, err := a.ScanAgentMCP("")
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if rows[1].Problem == "" {
		t.Fatal("tool restriction dropped")
	}
	for _, i := range []int{0, 2} {
		if _, err := a.ImportAgentMCP(rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(a.mcpPath())
	if bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("hidden")) || !bytes.Contains(raw, []byte("shop-2")) {
		t.Fatal(string(raw))
	}
	putDistributionFile(t, targets[0].Config, "{}")
	if _, err := a.ImportAgentMCP(rows[0]); err == nil {
		t.Fatal("accepted stale import")
	}
}

func TestAgentMCPOAuthAndBridge(t *testing.T) {
	a := distributionApp(t)
	var base, challenge, redirect string
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, base, base)
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":"%s/auth","token_endpoint":"%s/token","registration_endpoint":"%s/register"}`, base, base, base, base)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URLs []string `json:"redirect_uris"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.URLs) != 1 {
			t.Error("bad registration")
			return
		}
		redirect = body.URLs[0]
		fmt.Fprint(w, `{"client_id":"client","client_secret":"client-secret"}`)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_secret") != "client-secret" || r.FormValue("resource") != base {
			t.Error("token request lacks the client or the resource")
		}
		if r.FormValue("grant_type") == "refresh_token" {
			if r.FormValue("refresh_token") != "refresh-secret" {
				t.Error("wrong refresh token")
			}
			fmt.Fprint(w, `{"access_token":"access-secret","expires_in":3600}`)
			return
		}
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.FormValue("redirect_uri") != redirect || r.FormValue("code") != "valid" {
			t.Error("bad PKCE")
		}
		fmt.Fprint(w, `{"access_token":"expired","refresh_token":"refresh-secret","expires_in":1}`)
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-secret" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/elsewhere", scope="read write"`, base))
			w.WriteHeader(401)
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		var req struct {
			Method string
			ID     int
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "session")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18"}}`, req.ID)
			return
		}
		if r.Header.Get("Mcp-Session-Id") != "session" {
			t.Error("session lost")
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":%d,\"result\":{\"tools\":[{\"name\":\"read\"}]}}\n\n", req.ID)
	})
	v := MCPServer{Name: "remote", URL: base + "/mcp", Type: MCPHTTP}
	if err := a.SaveMCPServer(v); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := a.MCPLogin(ctx, v, func(raw string) error {
		u, _ := url.Parse(raw)
		q := u.Query()
		challenge = q.Get("code_challenge")
		if q.Get("scope") != "read write" {
			t.Error("asked for", q.Get("scope"))
		}
		for _, state := range []string{"wrong", q.Get("state")} {
			res, err := http.Get(q.Get("redirect_uri") + "?code=valid&state=" + state)
			if err != nil {
				return err
			}
			res.Body.Close()
			if state == "wrong" && res.StatusCode != 400 {
				t.Fatal("accepted wrong state")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if res := a.TestMCPServer(ctx, "", "", "remote"); !res.OK || len(res.Tools) != 1 {
		t.Fatal(res)
	}
	f, _ := a.readMCPFile()
	v = f.Servers[0]
	var out bytes.Buffer
	err = a.runBridge(ctx, v.BridgeID, strings.NewReader("{\"method\":\"initialize\",\"id\":7}\n{\"method\":\"tools/list\",\"id\":8}\n"), &out)
	if err != nil || !strings.Contains(out.String(), "read") {
		t.Fatal(out.String(), err)
	}
	raw, _ := os.ReadFile(a.mcpPath())
	if strings.Contains(string(raw), "secret") {
		t.Fatal("token in config")
	}
	if err := a.MCPLogin(ctx, v, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.oauthAccess(ctx, v, ""); err == nil {
		t.Fatal("token retained")
	}
	if err := a.DeleteMCPServer(v.Name); err != nil {
		t.Fatal(err)
	}
	if a.runBridge(context.Background(), v.BridgeID, strings.NewReader(""), io.Discard) == nil {
		t.Fatal("deleted bridge still works")
	}
}

func TestAgentSkillGitInstallAndUpdate(t *testing.T) {
	a := distributionApp(t)
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(b), err)
		}
	}
	git("init")
	doc := filepath.Join(repo, "skills", "hello", "SKILL.md")
	commit := func(body string) {
		putDistributionFile(t, doc, "---\nname: hello\n---\n"+body)
		git("add", ".")
		git("-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-m", "test")
	}
	putDistributionFile(t, filepath.Join(filepath.Dir(doc), ".env"), "secret")
	commit("hello")
	ctx := context.Background()
	list, _, err := GitSkillBundles(ctx, repo)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	targets, _ := a.AgentTargets()
	if _, err := a.InstallAgentSkill(list[0], targets[0], nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.InstallAgentSkill(list[0], targets[0], nil); err == nil {
		t.Fatal("overwrote existing skill")
	}
	rows, err := a.ScanAgentSkills()
	if err != nil || len(rows) != 1 || rows[0].Origin.Repo != repo {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if _, err := os.Stat(filepath.Join(row.Skill.Dir, ".env")); !os.IsNotExist(err) {
		t.Fatal("copied .env")
	}
	zipPath := filepath.Join(t.TempDir(), "hello.zip")
	if err := list[0].Export(zipPath); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportSkill(SkillPersonal, "", zipPath); err != nil {
		t.Fatal(err)
	}
	if b, err := CheckSkillUpdate(ctx, row); b != nil || err != nil {
		t.Fatal("false update", err)
	}
	commit("new")
	b, err := CheckSkillUpdate(ctx, row)
	if b == nil || err != nil {
		t.Fatal("missed update", err)
	}
	file := filepath.Join(row.Skill.Dir, "SKILL.md")
	original, _ := os.ReadFile(file)
	putDistributionFile(t, file, "local change")
	if _, err := a.InstallAgentSkill(b, row.Target, &row); err == nil {
		t.Fatal("overwrote local edits")
	}
	putDistributionFile(t, file, string(original))
	backup, err := a.InstallAgentSkill(b, row.Target, &row)
	if err != nil || !fileExists(filepath.Join(backup, "SKILL.md")) {
		t.Fatal("missing backup", err)
	}
	if _, _, err := GitSkillBundles(ctx, "https://user:pass@example.invalid/repo"); err == nil {
		t.Fatal("accepted credentials")
	}
}

func TestAgentMCPSecretDestination(t *testing.T) {
	a := distributionApp(t)
	v := MCPServer{Name: "remote", URL: "https://example.org/mcp", Type: MCPHTTP, Headers: []MCPVar{{Key: "Authorization", Value: "Bearer protected"}}}
	if err := a.SaveMCPServer(v); err != nil {
		t.Fatal(err)
	}
	f, _ := a.readMCPFile()
	v = f.Servers[0]
	if err := a.SaveMCPServer(v); err != nil {
		t.Fatal(err)
	}
	_, headers, err := a.mcpValues("", v)
	if err != nil || headers["Authorization"] != "Bearer protected" {
		t.Fatal("masked edit cleared a credential")
	}
	rows, err := a.ScanAgentMCP(v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.PublishAgentMCP(rows[0]); err != nil {
		t.Fatal(err)
	}
	f, _ = a.readMCPFile()
	v = f.Servers[0]
	v.URL = "https://other.example.org/mcp"
	if err := a.SaveMCPServer(v); err == nil {
		t.Fatal("sent a retained credential to a new address")
	}
	f.Servers[0] = v
	if err := a.writeMCPFile(f); err != nil {
		t.Fatal(err)
	}
	if err := a.runBridge(context.Background(), v.BridgeID, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("bridge accepted modified target")
	}
}
