//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestConnectorWebhookIndex(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &credentials.MemorySecrets{}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.Node == "" || cfg.IndexBin == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		switch strings.Count(string(body), "tool_result") {
		case 0:
			return &fakemodel.ToolCall{Name: "ask_user_question", Input: map[string]any{"questions": []any{map[string]string{"id": "order", "question": "先跑哪组测试？"}}}}, ""
		case 1:
			if !strings.Contains(string(body), "优先跑单测") {
				t.Error("missing answer")
			}
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "pwd"}}, ""
		default:
			return nil, "已完成"
		}
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("test", "deepseek-official", model.URL, "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	replies := make(chan string, 8)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Text string }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad callback")
		}
		replies <- body.Text
	}))
	defer hook.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	c := connectors.Config{Platform: connectors.Webhook, Enabled: true, Bot: "index", Owner: "me", Port: port}
	k := connectors.Keys{Token: "test-only-webhook-key", Aux: hook.URL}
	if err = a.ChatLinks.Save(c, k); err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(a.ChatLinks.Status(c.Platform), "监听") && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	post := func(id, text string) {
		payload, _ := json.Marshal(map[string]string{"sender": "me", "chat": "room", "thread": "topic", "id": id, "text": text})
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/chat", strings.NewReader(string(payload)))
		req.Header.Set("Authorization", "Bearer "+k.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 202 {
			t.Fatal(res.Status)
		}
	}
	next := func() string {
		select {
		case text := <-replies:
			return text
		case <-ctx.Done():
			t.Fatal(ctx.Err(), a.ChatLinks.Status(c.Platform))
			return ""
		}
	}
	post("q", "执行验证")
	for i, cmd := range []string{"/回答 ", "/允许 "} {
		text := next()
		_, suffix, ok := strings.Cut(text, cmd)
		if !ok {
			t.Fatalf("missing %s in %q", cmd, text)
		}
		v := cmd + strings.Fields(suffix)[0]
		if i == 0 {
			v += " 优先跑单测"
		}
		post([]string{"a", "b"}[i], v)
	}
	if v := next(); v != "已完成" {
		t.Fatal(v)
	}
	log, err := os.ReadFile(filepath.Clean(a.Bridge.AuditLog))
	if err != nil || strings.Count(string(log), `"reviewedBy":"connector:`) != 2 || !strings.Contains(string(log), "allowed-once") {
		t.Fatalf("audit: %v %s", err, log)
	}
}
