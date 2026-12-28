package screen

import (
	"context"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestScreenListAdvertisesPreviewWithoutStartingIt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("screen sharing is macOS only")
	}
	m, helper := scripted(func(cmd map[string]any, id uint64) []helperReply {
		return []helperReply{{Type: "list"}}
	})
	m.cmd = &exec.Cmd{}
	list, err := m.List(context.Background())
	if err != nil || !list.Supported || !list.CanPreview {
		t.Fatalf("missing preview capability: %+v %v", list, err)
	}
	if len(helper.cmds) != 1 || helper.cmds[0]["cmd"] != "list" || m.viewerID != "phone" || !m.streaming {
		t.Fatal("probing preview changed the running viewer")
	}
}

func TestScreenPreviewGuardsCaptureAndInput(t *testing.T) {
	m, helper := scripted(func(cmd map[string]any, id uint64) []helperReply {
		return []helperReply{{Type: "started", Clipboard: true, LocalCursor: true, InputFeedback: true}}
	})
	m.cmd = &exec.Cmd{}
	m.streaming = false
	ctx := context.Background()
	q := mesh.ScreenStartRequest{Preview: true, DisplayID: 2, Audio: true, MaxWidth: 4000, FPS: 60, LocalCursor: true, WindowID: 41, FitWidth: 800, FitHeight: 1200, Pulse: true, FrameFeedback: true}
	r, err := m.Start(ctx, "phone", 14, q)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("phone")
	if r.LocalCursor || r.Clipboard || r.InputFeedback || !m.preview {
		t.Fatal("preview advertised control")
	}
	cmd := helper.cmds[0]
	for k, v := range map[string]any{"cmd": "start", "preview": true, "audio": false, "localCursor": false, "displayId": float64(2), "windowId": float64(0), "fitWidth": float64(0), "fitHeight": float64(0), "maxWidth": float64(800), "fps": float64(10), "bitrateKbps": float64(650)} {
		if cmd[k] != v {
			t.Errorf("%s: got %v want %v", k, cmd[k], v)
		}
	}
	if _, err = m.Start(ctx, "other", 15, q); err == nil {
		t.Error("preview stole an active viewer")
	}
	for _, kind := range []string{"move", "leftDown", "keyUp", "text"} {
		if m.ViewerInput("phone", 14, mesh.ScreenInputRequest{Kind: kind}) == nil {
			t.Errorf("accepted preview %s", kind)
		}
	}
	if _, err = m.ViewerWindows(ctx, "phone", 14, mesh.ScreenWindowsRequest{Thumbnails: true}); err == nil {
		t.Error("preview received windows")
	}
	if _, err = m.ViewerClipboard(ctx, "phone", 14); err == nil || m.SetViewerClipboard(ctx, "phone", 14, "x") == nil {
		t.Error("preview accessed clipboard")
	}
	if len(helper.cmds) != 1 {
		t.Fatalf("commands escaped preview: %d", len(helper.cmds))
	}
	q.Preview = false
	r, err = m.Start(ctx, "phone", 14, q)
	if err != nil || !r.LocalCursor || !r.InputFeedback || !r.Clipboard {
		t.Fatalf("takeover: %+v %v", r, err)
	}
	q.Preview = true
	if _, err = m.Start(ctx, "phone", 19, q); err == nil {
		t.Error("preview interrupted full screen")
	}
}

func TestScreenViewerRoutesAndFeedback(t *testing.T) {
	buf := new(inputBuffer)
	m, out, stop := watched(buf)
	m.connID = 42
	m.clipboard = true
	ctx := context.Background()
	if m.ViewerInput("phone", 1, mesh.ScreenInputRequest{Kind: "leftDown"}) == nil {
		t.Error("old path clicked")
	}
	if _, e := m.ViewerClipboard(ctx, "phone", 1); e == nil || m.SetViewerClipboard(ctx, "phone", 1, "x") == nil {
		t.Error("old path accessed clipboard")
	}
	if _, e := m.ViewerWindows(ctx, "phone", 1, mesh.ScreenWindowsRequest{Thumbnails: true}); e == nil {
		t.Error("old path retrieved titles")
	}
	if buf.Len() != 0 {
		t.Fatal("unexpected helper input")
	}
	m.inputAck, m.keyLayout = 12, "browser"
	for _, preview := range []bool{false, true} {
		m.preview = preview
		m.pulse(stop, true, time.Now())
		p := (*out)[len(*out)-1].data.(mesh.ScreenPulse)
		if preview && (p.InputAck != 0 || p.KeyLayout != "") || !preview && (p.InputAck != 12 || p.KeyLayout != "browser") {
			t.Errorf("preview=%v: %+v", preview, p)
		}
	}
}

func TestScreenWindowListThumbnailsAreBoundedAndOptIn(t *testing.T) {
	m, _ := scripted(func(cmd map[string]any, id uint64) []helperReply {
		windows := make([]mesh.ScreenWindow, 10)
		for i := range windows {
			windows[i] = mesh.ScreenWindow{ID: uint32(i + 1), Thumbnail: []byte{1, 2}}
		}
		windows[3].Thumbnail = make([]byte, (16<<10)+1)
		return []helperReply{{Type: "windows", ID: id + 98}, {Type: "windows", ID: id, Windows: windows}}
	})
	m.connID = 2
	for _, want := range []bool{false, true} {
		rows, err := m.ViewerWindows(context.Background(), "phone", 2, mesh.ScreenWindowsRequest{Thumbnails: want})
		if err != nil || len(rows.Windows) != 10 {
			t.Fatalf("windows: %v, %v", len(rows.Windows), err)
		}
		for i, w := range rows.Windows {
			if (len(w.Thumbnail) > 0) != (want && i < 8 && i != 3) {
				t.Errorf("thumbnails=%v row %d", want, i)
			}
		}
	}
}

func TestScreenAppStripAndFocusAreViewerOnly(t *testing.T) {
	ctx := context.Background()
	m, h := scripted(func(cmd map[string]any, id uint64) []helperReply {
		if cmd["cmd"] == "focus" {
			rep := helperReply{Type: "focus", ID: id}
			if cmd["windowId"] == float64(404) {
				rep.Error = "window closed"
			}
			return []helperReply{{Type: "focus", ID: id + 1, Error: "late reply"}, rep}
		}
		windows := make([]mesh.ScreenWindow, 20)
		for i := range windows {
			windows[i] = mesh.ScreenWindow{ID: uint32(i + 1), App: "Notes", Title: "private", Icon: []byte{1}, Thumbnail: []byte{2}}
		}
		windows[5].Icon = make([]byte, 12<<10+1)
		return []helperReply{{Type: "windows", ID: id, Windows: windows}}
	})
	m.connID = 33
	m.preview = true
	focus := mesh.ScreenFocusRequest{WindowID: 22}
	if m.FocusWindow(ctx, "phone", 33, focus) == nil {
		t.Fatal("preview switched apps")
	}
	m.preview = false
	if m.FocusWindow(ctx, "phone", 32, focus) == nil || m.FocusWindow(ctx, "wrong", 33, focus) == nil ||
		m.FocusWindow(ctx, "phone", 33, mesh.ScreenFocusRequest{}) == nil ||
		m.FocusWindow(ctx, "phone", 33, mesh.ScreenFocusRequest{WindowID: 7, Previous: true}) == nil || len(h.cmds) != 0 {
		t.Fatal("a stale viewer or ambiguous target reached the helper")
	}
	apps, err := m.ViewerWindows(ctx, "phone", 33, mesh.ScreenWindowsRequest{Scope: "apps", Thumbnails: true})
	if err != nil || len(apps.Windows) != 12 || h.cmds[0]["thumbnails"] != false {
		t.Fatalf("app strip: %v", err)
	}
	for i, w := range apps.Windows {
		if w.Title != "" || len(w.Thumbnail) > 0 || (len(w.Icon) > 0) != (i != 5) {
			t.Errorf("unexpected metadata at %d", i)
		}
	}
	if m.FocusWindow(ctx, "phone", 33, focus) != nil ||
		m.FocusWindow(ctx, "phone", 33, mesh.ScreenFocusRequest{Previous: true}) != nil ||
		m.FocusWindow(ctx, "phone", 33, mesh.ScreenFocusRequest{WindowID: 404}) == nil {
		t.Fatal("focus result did not match helper")
	}
	if h.cmds[1]["windowId"] != float64(22) || h.cmds[2]["previous"] != true || !m.streaming || m.connID != 33 {
		t.Fatal("selection changed the capture or used the wrong window")
	}
}
