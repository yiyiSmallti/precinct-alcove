package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func desktopTestApp(t *testing.T) *App {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func TestDesktopAttachmentBoundaries(t *testing.T) {
	a := desktopTestApp(t)
	for _, name := range []string{"../x", "/tmp/x", "..", "a/b", "a\\b", "C:x", "a\nb", "."} {
		if _, err := a.receiveChunk("alice", mesh.AttachmentChunk{Name: name, Final: true}); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	data := bytes.Repeat([]byte{1}, mesh.AttachmentChunkSize)
	receipt, err := a.receiveChunk("alice", mesh.AttachmentChunk{Name: "测试.txt", Data: data})
	if err != nil || receipt.Token == "" || receipt.Path != "" {
		t.Fatal(receipt, err)
	}
	end := mesh.AttachmentChunk{Token: receipt.Token, Offset: int64(len(data)), Final: true, Data: []byte("end")}
	if _, err := a.receiveChunk("bob", end); err == nil {
		t.Fatal("foreign upload")
	}
	if _, err := a.receiveChunk("alice", mesh.AttachmentChunk{Token: end.Token, Final: true}); err == nil {
		t.Fatal("wrong offset")
	}
	result, err := a.receiveChunk("alice", end)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(got, append(data, end.Data...)) {
		t.Fatal("corrupt file", err)
	}
	if _, err := a.receiveChunk("alice", end); err == nil {
		t.Fatal("token reused")
	}
}

func TestDesktopTaskConfirmAndMerge(t *testing.T) {
	a := desktopTestApp(t)
	repo := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	git("init", "-q")
	git("commit", "--allow-empty", "-m", "base")
	w, err := a.Workspaces.Create("repo", repo)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := a.PrepareWorktree(w, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-test", Title: "测试", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "file"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	req := mesh.TaskMutation{WorkspaceID: w.ID, TaskID: "chat-test"}
	call := func(role, method string) error {
		b, _ := json.Marshal(req)
		_, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: role, DeviceID: "desktop"}, method, b)
		return err
	}
	if call(mesh.RoleFull, mesh.MethodTaskDelete) == nil {
		t.Fatal("no confirmation")
	}
	req.Confirmed = true
	if call(mesh.RoleFull, mesh.MethodTaskDelete) == nil {
		t.Fatal("dirty branch removed")
	}
	if call(mesh.RoleReadOnly, mesh.MethodTaskMerge) == nil {
		t.Fatal("read-only merge")
	}
	if err := call(mesh.RoleFull, mesh.MethodTaskMerge); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(repo, "file"))
	if err != nil || string(b) != "new" {
		t.Fatal(err, string(b))
	}
	if err := call(mesh.RoleFull, mesh.MethodTaskDelete); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Tasks.Get(w.ID, req.TaskID); ok {
		t.Fatal("task still present")
	}
}

type countingDesktop struct {
	fakeController
	count atomic.Int32
}

func (c *countingDesktop) RemoteTerminalSend(context.Context, string, string, string) error {
	c.count.Add(1)
	return nil
}
func TestDesktopPromptRetry(t *testing.T) {
	a := desktopTestApp(t)
	w, err := a.Workspaces.Create("workspace", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &countingDesktop{}
	a.Terminals = host
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "term-test", Terminal: &tasks.Terminal{Program: "claude"}}); err != nil {
		t.Fatal(err)
	}
	p := mesh.TrustedPeer{DeviceID: "A", Role: mesh.RoleFull}
	r := mesh.DesktopSend{ID: "one", Epoch: a.desktop.generation(), Prompt: mesh.TaskSendRequest{WorkspaceID: w.ID, SessionID: "term-test", Text: "hello"}}
	for range 2 {
		if _, err := a.sendOnce(context.Background(), p, r); err != nil {
			t.Fatal(err)
		}
	}
	missing := r
	missing.ID = "other"
	missing.Prompt.SessionID = "chat-removed"
	if _, err := a.sendOnce(context.Background(), p, missing); err == nil || !strings.Contains(err.Error(), "任务已不存在") {
		t.Fatalf("missing task: %v", err)
	}
	r.Prompt.Text = "changed"
	if _, err := a.sendOnce(context.Background(), p, r); err == nil {
		t.Fatal("id collision")
	}
	r.Epoch = "stale"
	if _, err := a.sendOnce(context.Background(), p, r); err == nil || host.count.Load() != 1 {
		t.Fatal("duplicate prompt")
	}
}

func TestDesktopWebClient(t *testing.T) {
	a := desktopTestApp(t)
	if _, ok := a.WebClientInfo(); ok {
		t.Fatal("enabled by default")
	}
	w, err := a.Workspaces.Create("网页测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeController{}
	a.Terminals = host
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "term-web", Title: "任务一", Terminal: &tasks.Terminal{Program: "shell"}}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{mesh.RoleReadOnly, mesh.RoleFull} {
		if err := a.startWebClient(role, webInterfaces()[:1]); err != nil {
			t.Fatal(err)
		}
		info, _ := a.WebClientInfo()
		client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if fmt.Sprintf("%X", sha256.Sum256(cs.PeerCertificates[0].Raw)) != info.Fingerprint {
				return fmt.Errorf("wrong certificate")
			}
			return nil
		}}}}
		token := ""
		post := func(r webAction, origin string, status int) string {
			b, _ := json.Marshal(r)
			req, _ := http.NewRequest("POST", info.Addresses[0]+"/api", bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != status {
				t.Fatalf("%s: %d %s", r.Action, resp.StatusCode, body)
			}
			return string(body)
		}
		pair := webAction{Action: "pair", Code: info.Code}
		post(pair, "https://bad.invalid", 403)
		post(webAction{Action: "state"}, "", 401)
		var login struct{ Token string }
		if json.Unmarshal([]byte(post(pair, info.Addresses[0], 200)), &login) != nil || login.Token == "" {
			t.Fatal("login failed")
		}
		token = login.Token
		post(pair, "", 401)
		state := post(webAction{Action: "state", Workspace: w.ID, Task: "term-web"}, "", 200)
		if !strings.Contains(state, "任务一") || strings.Contains(state, "credentials") || strings.Contains(state, w.Dir) {
			t.Fatal(state)
		}
		status := 403
		if role == mesh.RoleFull {
			status = 200
		}
		post(webAction{Action: "input", Workspace: w.ID, Task: "term-web", Text: "echo\r"}, "", status)
		answers, finish := a.TrackExternalApproval(w.ID, "terminal:term-web", alrt.ApprovalRequest{RequestID: "web-test", SessionID: "term-web"})
		post(webAction{Action: "approve", RequestID: "web-test", Outcome: alrt.AllowedOnce}, "", status)
		if role == mesh.RoleFull {
			select {
			case ans := <-answers:
				if ans.Outcome != alrt.AllowedOnce {
					t.Fatal(ans)
				}
			case <-time.After(time.Second):
				t.Fatal("not answered")
			}
		}
		finish()
		post(webAction{Action: "logout"}, "", 200)
		post(webAction{Action: "state"}, "", 401)
		client.CloseIdleConnections()
	}
	before, _ := a.WebClientInfo()
	if err := a.StartWebClient(mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	after, _ := a.WebClientInfo()
	if after.Fingerprint != before.Fingerprint || after.Addresses[0] != before.Addresses[0] || after.Role != mesh.RoleReadOnly || after.Code == "" || after.Connected {
		t.Fatal("failed to rotate pairing code")
	}
	if len(host.inputs) != 1 {
		t.Fatal(host.inputs)
	}
	a.StopWebClient()
	if _, ok := a.WebClientInfo(); ok {
		t.Fatal("listener still registered")
	}
}

func TestDesktopWebLocalBoundary(t *testing.T) {
	n := &net.IPNet{IP: net.IPv4(192, 168, 32, 9), Mask: net.CIDRMask(24, 32)}
	local := &net.TCPAddr{IP: n.IP, Port: 4100}
	c := webClient{networks: map[string]*net.IPNet{local.String(): n}}
	ctx := context.WithValue(context.Background(), http.LocalAddrContextKey, local)
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+local.String()+"/", nil)
	for _, test := range []struct {
		from string
		ok   bool
	}{{"192.168.32.11", true}, {"192.168.31.9", false}, {"203.0.113.3", false}, {"127.0.0.1", false}} {
		req.RemoteAddr = net.JoinHostPort(test.from, "1234")
		if c.allowed(req) != test.ok {
			t.Fatal(test.from)
		}
	}
	req.RemoteAddr = "192.168.32.11:1234"
	req.Host = "malicious.invalid:4100"
	if c.allowed(req) {
		t.Fatal("unexpected Host")
	}
}

// Polls must list requests in a stable order, and a question is answered
// with the very request the page was shown.
func TestDesktopWebQuestions(t *testing.T) {
	a := desktopTestApp(t)
	w, err := a.Workspaces.Create("提问", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var answers <-chan []alrt.Answer
	for _, id := range []string{"c", "a", "e", "b", "d"} {
		ch, finish := a.TrackExternalQuestion(w.ID, "terminal:x", alrt.QuestionRequest{RequestID: id, Questions: []alrt.Question{{ID: "q", Question: "选哪个？"}}})
		defer finish()
		if id == "b" {
			answers = ch
		}
		_, done := a.TrackExternalApproval(w.ID, "terminal:x", alrt.ApprovalRequest{RequestID: id})
		defer done()
	}
	for range 20 {
		out, err := a.webAction(context.Background(), mesh.RoleReadOnly, webAction{Action: "state"})
		if err != nil {
			t.Fatal(err)
		}
		state, order := out.(map[string]any), ""
		for _, p := range state["approvals"].([]mesh.PendingApproval) {
			order += p.Request.RequestID
		}
		for _, q := range state["questions"].([]mesh.PendingQuestion) {
			order += q.Request.RequestID
		}
		if order != "abcdeabcde" {
			t.Fatal("unstable order", order)
		}
	}
	req := webAction{Action: "answer", RequestID: "b", Answers: []alrt.Answer{{ID: "q", Custom: "第二个"}}}
	if _, err := a.webAction(context.Background(), mesh.RoleReadOnly, req); err == nil {
		t.Fatal("read-only answer")
	}
	if _, err := a.webAction(context.Background(), mesh.RoleFull, req); err != nil {
		t.Fatal(err)
	}
	if got := <-answers; len(got) != 1 || got[0].Custom != "第二个" {
		t.Fatal(got)
	}
}
