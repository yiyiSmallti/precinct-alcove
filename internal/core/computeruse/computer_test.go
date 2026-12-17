package computeruse

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type mockDriver func(context.Context, Request) (Result, error)

func (f mockDriver) Run(c context.Context, r Request) (Result, error) { return f(c, r) }

var editor = Application{Name: "Editor", Bundle: "test.editor", PID: 42, Path: "/test/Editor", Start: "123"}

func TestComputerGrants(t *testing.T) {
	calls := 0
	other := editor
	other.Name = "Hidden"
	other.PID++
	s := New(mockDriver(func(_ context.Context, q Request) (Result, error) {
		if q.Tool == "list_apps" {
			return Result{Apps: []Application{editor, other}}, nil
		}
		if q.Target != editor {
			t.Fatalf("target=%+v", q.Target)
		}
		calls++
		return Result{}, nil
	}))
	for _, name := range []string{"1Password", "System Settings", "SystemSettings.exe", "System Preferences", "密码", "Keychain Access", "KeePassXC", "Proton Pass", "Bitwarden", "Alcove"} {
		a := editor
		a.Name = name
		if s.Allow(a, true) == nil {
			t.Errorf("granted %s", name)
		}
	}
	call := func(app string) error {
		_, err := s.Call(t.Context(), "list_windows", map[string]any{"app": app})
		return err
	}
	if call("Editor") == nil {
		t.Fatal("default allowed")
	}
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pid:42", "test.editor", "Editor"} {
		if err := call(name); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Call(t.Context(), "list_apps", nil)
	if err != nil || strings.Contains(string(r.Data), "Hidden") || !strings.Contains(string(r.Data), "Editor") || strings.Contains(string(r.Data), editor.Path) {
		t.Fatalf("inventory %s, %v", r.Data, err)
	}
	restarted := editor
	restarted.Start = "456"
	if s.Allowed(restarted) || call("pid:43") == nil || call("dit") == nil {
		t.Fatal("non-exact match")
	}
	s.Allow(editor, false)
	if call("Editor") == nil || calls != 3 {
		t.Fatalf("calls %d", calls)
	}
	s.Close()
	if s.Allow(editor, true) == nil {
		t.Fatal("closed session reopened")
	}
}

func TestComputerRevokeInFlight(t *testing.T) {
	started := make(chan struct{})
	s := New(mockDriver(func(ctx context.Context, q Request) (Result, error) {
		close(started)
		<-ctx.Done()
		return Result{Image: "sensitive"}, nil
	}))
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, err := s.Call(t.Context(), "screenshot", map[string]any{"app": "pid:42"})
		if err == nil || r.Image != "" {
			t.Error("result after revocation")
		}
	}()
	<-started
	s.Allow(editor, false)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("revocation didn't cancel driver")
	}
}

func TestComputerToolValidation(t *testing.T) {
	for _, tt := range []struct {
		tool, raw string
		ok        bool
	}{
		{"click", `{"x":0,"y":2,"mouseButton":"middle"}`, true},
		{"click", `{"x":1}`, false}, {"click", `{"x":1,"y":2,"ref":"a"}`, false},
		{"click", `{"ref":"abc","clickCount":4}`, false}, {"scroll", `{"ref":"a","direction":"down","pages":2}`, true},
		{"scroll", `{"ref":"a","direction":"bad"}`, false}, {"press_key", `{"key":"Cmd+Tab"}`, false},
		{"press_key", `{"key":"Ctrl+A"}`, true}, {"press_key", `{"key":"Alt+F4"}`, false},
		{"type_text", `{"text":"中文🌳"}`, true}, {"set_value", `{"ref":"e","value":""}`, true},
		{"screenshot", `{"windowId":0}`, false}, {"screenshot", `{"windowId":1,"windowIndex":0}`, false},
		{"drag", `{"fromRef":"e","toRef":"f"}`, true}, {"drag", `{"fromX":0,"fromY":1,"toX":2,"toY":-1}`, false},
		{"get_app_state", `{"maxElements":2.5}`, false}, {"get_app_state", `{"target":{"pid":1}}`, false},
		{"request_accessibility", `{}`, false},
	} {
		args := map[string]any{"app": "test"}
		if err := json.Unmarshal([]byte(tt.raw), &args); err != nil {
			t.Fatal(err)
		}
		if err := validate(tt.tool, args); (err == nil) != tt.ok {
			t.Errorf("%s %s: %v", tt.tool, tt.raw, err)
		}
	}
}

func TestComputerActionFollowsSameWindow(t *testing.T) {
	calls := 0
	s := New(mockDriver(func(ctx context.Context, q Request) (Result, error) {
		calls++
		if calls == 1 && q.Tool == "click" {
			return Result{Data: json.RawMessage(`{"sent":true,"windowId":11}`)}, nil
		}
		if q.Tool != "get_app_state" || q.Args["windowId"] != int64(11) || q.Args["noScreenshot"] != true || q.Target != editor {
			t.Fatalf("bad follow-up %+v", q)
		}
		return Result{}, context.DeadlineExceeded
	}))
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	r, err := s.Call(t.Context(), "click", map[string]any{"app": "Editor", "ref": "r", "noScreenshot": true})
	if err != nil || !strings.Contains(string(r.Data), `"sent":true`) || !strings.Contains(string(r.Data), "observationError") || calls != 2 {
		t.Fatalf("result=%s calls=%d err=%v", r.Data, calls, err)
	}
}
