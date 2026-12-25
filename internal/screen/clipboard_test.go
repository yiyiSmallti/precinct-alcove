package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// scriptedHelper answers the commands written to it. No helper runs, so the
// clipboard of the computer running the tests is never touched.
type scriptedHelper struct {
	m    *Manager
	cmds []map[string]any
	on   func(cmd map[string]any, id uint64) []helperReply
}

func (h *scriptedHelper) Close() error { return nil }
func (h *scriptedHelper) Write(b []byte) (int, error) {
	var cmd map[string]any
	if err := json.Unmarshal(b, &cmd); err != nil {
		return 0, err
	}
	h.cmds = append(h.cmds, cmd)
	id, _ := cmd["id"].(float64)
	for _, rep := range h.on(cmd, uint64(id)) {
		h.m.waitCh <- rep
	}
	return len(b), nil
}

func scripted(on func(map[string]any, uint64) []helperReply) (*Manager, *scriptedHelper) {
	m := &Manager{viewerID: "phone", streaming: true, clipboard: true, waitCh: make(chan helperReply, 8)}
	h := &scriptedHelper{m: m, on: on}
	m.stdin = h
	return m, h
}

func TestScreenClipboard(t *testing.T) {
	var logged bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(old)
	ctx := context.Background()
	board := helperReply{Type: "clipboard", Text: "机密文字"}
	m, h := scripted(func(cmd map[string]any, id uint64) []helperReply {
		if cmd["cmd"] == "clipboardSet" {
			board = helperReply{Type: "clipboard", Text: cmd["text"].(string)}
			return []helperReply{{Type: "clipboard", ID: id}}
		}
		rep := board
		rep.ID = id
		// The answer to one given up on comes first.
		return []helperReply{{Type: "clipboard", ID: id - 1, Text: "旧的"}, rep}
	})
	if got, err := m.Clipboard(ctx, "phone"); err != nil || got != (mesh.ScreenClipboard{Text: "机密文字"}) {
		t.Fatal(got, err)
	}
	if err := m.SetClipboard(ctx, "phone", "来自手机\n第二行"); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Clipboard(ctx, "phone"); err != nil || got.Text != "来自手机\n第二行" {
		t.Fatal(got, err)
	}
	// A password manager's is not told, even if a helper let it slip.
	board = helperReply{Type: "clipboard", Text: "hunter2", Concealed: true}
	if got, err := m.Clipboard(ctx, "phone"); err != nil || got != (mesh.ScreenClipboard{Concealed: true}) {
		t.Fatal(got, err)
	}
	board = helperReply{Type: "clipboard", Text: "a" + strings.Repeat("字", mesh.MaxScreenClipboard/3+1)}
	if got, err := m.Clipboard(ctx, "phone"); err != nil || !got.Truncated || len(got.Text) > mesh.MaxScreenClipboard || strings.Trim(got.Text[1:], "字") != "" {
		t.Fatal(len(got.Text), got.Truncated, err)
	}

	// Nothing reaches the helper for anyone but the viewer, or too much text.
	n := len(h.cmds)
	for _, peer := range []string{"other", ""} {
		if _, err := m.Clipboard(ctx, peer); err == nil {
			t.Fatal("read by", peer)
		}
		if err := m.SetClipboard(ctx, peer, "x"); err == nil {
			t.Fatal("written by", peer)
		}
	}
	if m.SetClipboard(ctx, "phone", strings.Repeat("x", mesh.MaxScreenClipboard+1)) == nil || m.SetClipboard(ctx, "phone", "") == nil {
		t.Fatal("accepted bad text")
	}
	m.clipboard = false
	if _, err := m.Clipboard(ctx, "phone"); err == nil || !strings.Contains(err.Error(), "更新") {
		t.Fatal(err)
	}
	m.clipboard = true
	m.Stop("phone")
	n++ // the stop
	if _, err := m.Clipboard(ctx, "phone"); err == nil || len(h.cmds) != n {
		t.Fatalf("read after the view ended: %v", h.cmds[n-1:])
	}
	if s := logged.String(); strings.Contains(s, "机密") || strings.Contains(s, "手机") || strings.Contains(s, "hunter2") {
		t.Fatalf("logged the text: %s", s)
	}
}

// While macOS asks the user about the read, the viewer may change.
func TestScreenClipboardViewerChanged(t *testing.T) {
	m, _ := scripted(func(map[string]any, uint64) []helperReply { return nil })
	got := make(chan error, 1)
	go func() {
		out, err := m.Clipboard(context.Background(), "phone")
		if out.Text != "" {
			t.Error("told the last viewer")
		}
		got <- err
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		m.mu.Lock()
		asked := m.clipboardID == 1
		if asked {
			m.viewerID = "tablet"
		}
		m.mu.Unlock()
		if asked {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never asked")
		}
	}
	m.waitCh <- helperReply{Type: "clipboard", ID: 1, Text: "x"}
	if err := <-got; err == nil {
		t.Fatal("no error")
	}
}

func TestScreenMaxKbps(t *testing.T) {
	abr := newABRController(abrInitialKbps, 1500)
	if abr.kbps != 1500 {
		t.Fatal("starts above the limit", abr.kbps)
	}
	abr.step(100, 128)
	for range 40 {
		if kbps, _ := abr.step(0, 128); kbps > 1500 {
			t.Fatal("rose above the limit", kbps)
		}
	}
	if abr.kbps != 1500 {
		t.Fatal("did not come back to the limit", abr.kbps)
	}

	start := func(req mesh.ScreenStartRequest) (any, *Manager) {
		m, h := scripted(func(cmd map[string]any, _ uint64) []helperReply {
			if cmd["cmd"] == "start" {
				return []helperReply{{Type: "started", Clipboard: true}}
			}
			return nil
		})
		m.clipboard = false
		m.cmd = &exec.Cmd{} // keeps Start from launching one
		out, err := m.Start(context.Background(), "phone", 1, req)
		if err != nil || !out.Clipboard || !m.clipboard {
			t.Fatal(out, err)
		}
		return h.cmds[0]["bitrateKbps"], m
	}
	for _, c := range []struct {
		bitrate, max int
		want         float64
	}{{0, 0, 0}, {0, 1500, 1500}, {4000, 0, 4000}, {4000, 1500, 1500}, {1000, 1500, 1000}, {4000, 100, abrMinKbps}, {4000, -1, 4000}} {
		if got, _ := start(mesh.ScreenStartRequest{BitrateKbps: c.bitrate, MaxKbps: c.max}); got != c.want {
			t.Fatalf("%+v: asked for %v", c, got)
		}
	}
	if _, m := start(mesh.ScreenStartRequest{BitrateKbps: 4000, MaxKbps: 1500, FrameFeedback: true}); m.feedback == nil || m.feedback.ceiling != 1500 {
		t.Fatalf("feedback may exceed the limit: %+v", m.feedback)
	}
}
