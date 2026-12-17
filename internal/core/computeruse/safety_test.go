package computeruse

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
)

func TestComputerUnsafeInputNeverReachesDesktop(t *testing.T) {
	s := New(mockDriver(func(context.Context, Request) (Result, error) {
		t.Fatal("unsafe input or follow-up observation reached driver")
		return Result{}, nil
	}))
	defer s.Close()
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Cmd+Alt+Shift+Backspace", "shift+CMD+backspace", "Alt+CMD+Shift+Delete", "Shift+Delete", "Cmd+Backspace", "Cmd+V", "CTRL+v", "Shift+Ctrl+V", "Cmd+Alt+Shift+v", "Shift+Insert"} {
		if _, err := s.Call(t.Context(), "press_key", map[string]any{"app": editor.Name, "key": key}); err == nil {
			t.Errorf("accepted %q", key)
		}
	}
	if _, err := s.Call(t.Context(), "type_text", map[string]any{"app": editor.Name, "text": "\x16"}); err == nil {
		t.Error("accepted paste control character")
	}
	for _, key := range []string{"v", "Shift+V", "Backspace", "Ctrl+Backspace", "Ctrl+A"} {
		if !validKey(key) {
			t.Errorf("refused %q", key)
		}
	}
	if runtime.GOOS == "darwin" {
		if fields["windowId"].Maximum != 1<<32-1 {
			t.Fatal("wrong MCP schema")
		}
		for _, tool := range []string{"screenshot", "get_app_state", "press_key"} {
			args := map[string]any{"app": editor.Name, "windowId": float64(1 << 32)}
			if tool == "press_key" {
				args["key"] = "Return"
			}
			if _, err := s.Call(t.Context(), tool, args); err == nil {
				t.Fatalf("accepted invalid window for %s", tool)
			}
			args["windowId"] = float64(1<<32 - 1)
			if err := validate(tool, args); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestComputerRefreshAfterRestart(t *testing.T) {
	restarted := editor
	restarted.Start = "456"
	restarted.PID++
	var apps []Application
	var failure error
	s := New(mockDriver(func(_ context.Context, r Request) (Result, error) {
		if r.Tool == "list_apps" {
			return Result{Apps: apps}, failure
		}
		if r.Target != restarted {
			t.Fatalf("target %+v", r.Target)
		}
		return Result{}, nil
	}))
	defer s.Close()
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	_, old, _ := s.resolve(editor.Name)
	failure = errors.New("unavailable")
	if _, err := s.Inventory(t.Context()); err == nil || !s.Allowed(editor) {
		t.Fatal("failed refresh changed grant")
	}
	failure = nil
	apps = []Application{restarted}
	if _, err := s.Inventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if old.Err() == nil || s.Allowed(editor) || s.Allowed(restarted) {
		t.Fatal("stale grant or automatic transfer")
	}
	if err := s.Allow(restarted, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{editor.Name, editor.Bundle} {
		if _, err := s.Call(t.Context(), "list_windows", map[string]any{"app": name}); err != nil {
			t.Fatal(err)
		}
	}
	apps = append(apps, editor)
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.resolve(editor.Name); err == nil {
		t.Fatal("two live instances are still ambiguous")
	}
}

func TestComputerRefreshKeepsHiddenApp(t *testing.T) {
	apps := []Application{{Name: "Other", PID: 99, Path: "/other", Start: "1"}}
	s := New(mockDriver(func(context.Context, Request) (Result, error) { return Result{Apps: apps}, nil }))
	defer s.Close()
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inventory(t.Context()); err != nil || !s.Allowed(editor) {
		t.Fatal("an app without a visible window lost its grant", err)
	}
	apps[0].PID = editor.PID
	if _, err := s.Inventory(t.Context()); err != nil || s.Allowed(editor) {
		t.Fatal("a reused PID kept the old grant", err)
	}
}

func TestComputerMenuMnemonic(t *testing.T) {
	for key, want := range map[string]bool{"Alt+H": true, "Shift+alt+e": true, "Alt+1": true, "Alt+Left": false, "Ctrl+A": false, "a": false} {
		if menuMnemonic(key) != want {
			t.Errorf("%s: want %t", key, want)
		}
	}
}

func TestComputerRefreshPreservesNewGrant(t *testing.T) {
	var s *Session
	s = New(mockDriver(func(_ context.Context, _ Request) (Result, error) {
		return Result{}, s.Allow(editor, true)
	}))
	defer s.Close()
	if err := s.Allow(editor, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inventory(t.Context()); err != nil || !s.Allowed(editor) {
		t.Fatal("late inventory removed a new grant", err)
	}
}

type testDragMouse struct {
	point      dragPoint
	cancel     context.CancelFunc
	events     []string
	failAt     dragPoint
	releaseErr error
}

func (m *testDragMouse) position() (dragPoint, error) { return m.point, nil }
func (m *testDragMouse) move(p dragPoint) error {
	m.point = p
	m.events = append(m.events, "move")
	return nil
}
func (m *testDragMouse) check(p dragPoint) error {
	if p == m.failAt {
		return dragChanged
	}
	return nil
}
func (m *testDragMouse) button(down bool) error {
	if down {
		m.events = append(m.events, "down")
		if m.cancel != nil {
			m.cancel()
		}
	} else {
		m.events = append(m.events, "up")
		return m.releaseErr
	}
	return nil
}

func TestComputerDragAlwaysReleasesBeforeRestore(t *testing.T) {
	releaseErr := errors.New("release failed")
	original := dragPoint{9, 8}
	steps := []dragPoint{{1, 2}, {3, 4}}
	for _, tc := range []struct {
		name string
		want error
	}{
		{"cancel after down", context.Canceled}, {"target moved", dragChanged}, {"complete", nil}, {"release failure", releaseErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m := &testDragMouse{point: original}
			want := []string{"move", "down", "up", "move"}
			switch tc.want {
			case context.Canceled:
				m.cancel = cancel
			case dragChanged:
				m.failAt = steps[1]
			default:
				m.releaseErr = tc.want
				want = []string{"move", "down", "move", "up", "move"}
			}
			err := performDrag(ctx, m, steps)
			if !errors.Is(err, tc.want) || m.point != original || !slices.Equal(m.events, want) {
				t.Fatalf("err=%v cursor=%v events=%v", err, m.point, m.events)
			}
		})
	}
}
