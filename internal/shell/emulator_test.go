package shell

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestEmulatorScreenPoint(t *testing.T) {
	for _, tc := range []struct {
		x, y  float32
		size  image.Point
		want  emulator.Point
		valid bool
	}{
		{50, 0, image.Pt(100, 200), emulator.Point{}, true},
		{49, 50, image.Pt(100, 200), emulator.Point{X: 0, Y: .25}, false},
		{100, 100, image.Pt(100, 200), emulator.Point{X: .5, Y: .5}, true},
		{200, 150, image.Pt(200, 100), emulator.Point{X: 1, Y: 1}, true},
		{50, 0, image.Pt(200, 100), emulator.Point{X: .25, Y: 0}, false},
	} {
		p, valid := screenPoint(tc.x, tc.y, 200, 200, tc.size)
		if valid != tc.valid || p != tc.want {
			t.Errorf("%+v -> %+v %v", tc, p, valid)
		}
	}
}

// shownEmulator is the pane on screen, nil when there is none.
func shownEmulator(s *Shell) *emulatorPane {
	for p := range s.emulators {
		return p
	}
	return nil
}

// Split groups draw several panes in a frame, and each window only stops its own.
func TestEmulatorPanesPerWindow(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emulators = map[*emulatorPane]*deskWindow{}
	pane := func(w *deskWindow) *emulatorPane {
		p := &emulatorPane{}
		p.ctx, p.cancel = context.WithCancel(context.Background())
		s.emulators[p] = w
		return p
	}
	w := &deskWindow{}
	left, right, out := pane(nil), pane(nil), pane(w)
	end := s.emulatorFrame()
	s.emulators[left], s.emulators[right] = nil, nil
	end()
	if left.ctx == nil || right.ctx == nil || out.ctx == nil {
		t.Fatal("stopped a pane that is on screen")
	}
	s.emulatorFrame()()
	if left.ctx != nil || right.ctx != nil || out.ctx == nil {
		t.Fatal("main window must stop both its panes and only those")
	}
	s.closeDeskFrame(w)
	if out.ctx != nil || len(s.emulators) != 0 {
		t.Fatal("pane outlived its window")
	}
}

func TestEmulatorPanel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test fixtures")
	}
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := openWorkspace(s, "emulator-test")
	s.PickFiles = func() ([]string, error) { return nil, nil }
	dir := t.TempDir()
	t.Setenv("FIXTURE", dir)
	for bin, script := range map[string]string{
		"xcrun":  `echo '{"devices":{}}'`,
		"scrcpy": "exit 1", "ffmpeg": "exit 1", "emulator": "exit 0",
		"adb": `echo "$*" >> "$FIXTURE/args"
case "$*" in
"devices -l") echo "serial device model:TestPhone";;
"-s serial shell wm size") echo "Physical size: 200x400";;
"-s serial exec-out screencap -p") /bin/cat "$FIXTURE/frame";;
"-s serial logcat "*) echo "log from test device";;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, bin), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 100, 200))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "frame"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		shownEmulator(s).detach()
		for _, name := range composerAttach[&v.draft] {
			s.releaseImage(name)
		}
		delete(composerAttach, &v.draft)
	}()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v, %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	wait := func(cond func(*emulatorPane) bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			tt.Frame()
			s.mu.Lock()
			p := shownEmulator(s)
			ok := p != nil && p.busy == "" && cond(p)
			s.mu.Unlock()
			if ok {
				tt.Frame()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("panel stalled: %v", tt.Texts())
	}
	idle := func(*emulatorPane) bool { return true }
	railOpen(t, tt, "模拟器")
	wait(idle)
	if runtime.GOOS == "darwin" {
		click("Android")
	}
	wait(func(p *emulatorPane) bool { return len(p.devices) == 1 })
	click("连接")
	wait(func(p *emulatorPane) bool { return p.picture != nil })
	r, ok := tt.Find("设备画面")
	if !ok || r.H < 100 || r.W < 100 {
		t.Fatalf("missing screen: %v %v", r, tt.Texts())
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.ClickAt(x, y)
	tt.Frame()
	wait(idle)
	tt.Press(x, y)
	tt.Frame()
	tt.Move(x, y+40)
	tt.Frame()
	tt.Release(x, y+40)
	tt.Frame()
	wait(idle)
	trace, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(trace), "shell input tap 100 200") || !strings.Contains(string(trace), "shell input swipe 100 200") {
		t.Fatalf("touch failed: %s", trace)
	}
	// Video reuses one bitmap, also when the picture changes size.
	s.mu.Lock()
	picture := shownEmulator(s).picture
	s.mu.Unlock()
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewRGBA(image.Rect(0, 0, 200, 100))); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(dir, "next")
	for _, frame := range [][]byte{wide.Bytes(), data.Bytes()} {
		want, _ := png.DecodeConfig(bytes.NewReader(frame))
		if err := errors.Join(os.WriteFile(next, frame, 0600), os.Rename(next, filepath.Join(dir, "frame"))); err != nil {
			t.Fatal(err)
		}
		wait(func(p *emulatorPane) bool {
			if p.picture != picture {
				t.Error("a frame made another bitmap")
			}
			w, _ := picture.Size()
			return w == want.Width
		})
	}
	click("截图加入对话")
	wait(idle)
	paths := composerAttach[&v.draft]
	if len(paths) != 1 {
		t.Fatalf("draft attachment: %v %v", paths, tt.Texts())
	}
	if got, err := os.ReadFile(paths[0]); err != nil || !bytes.Equal(got, data.Bytes()) {
		t.Fatal("attachment mismatch", err)
	}
	click("日志")
	wait(func(p *emulatorPane) bool { return p.stop == nil && p.lines == "log from test device" })
	click("返回画面")
	wait(func(p *emulatorPane) bool { return p.picture != nil })
	s.mu.Lock()
	ctx := shownEmulator(s).ctx
	s.mu.Unlock()
	click("关闭「模拟器」")
	if ctx.Err() == nil || sideNow(t, s, v).emulator != nil {
		t.Fatal("attached after close")
	}
}

func TestEmulatorShotNeedsMessageBox(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "emulator-shot")
	s.mu.Lock()
	defer s.mu.Unlock()
	terminal := func(program string) *taskView {
		return &taskView{meta: tasks.Task{ID: "t", Terminal: &tasks.Terminal{Program: program, View: viewTerminal}}, term: &termState{}}
	}
	plain := terminal(termsess.Shell)
	before := len(s.pasted)
	if s.emulatorShotBlocked(plain) == "" || s.attachEmulatorShot(v, plain, []byte("png")) == nil {
		t.Fatal("a plain terminal took a picture it cannot send")
	}
	if len(plain.term.attach) != 0 || len(s.pasted) != before {
		t.Fatal("left a picture behind")
	}
	unreadable := terminal(termsess.Claude)
	unreadable.term.unreadable = "no transcript"
	if s.emulatorShotBlocked(unreadable) == "" {
		t.Fatal("a session without its conversation took a picture")
	}
	rich := terminal(termsess.Claude)
	if err := s.attachEmulatorShot(v, rich, []byte("png")); err != nil || len(rich.term.attach) != 1 {
		t.Fatal(err, rich.term.attach)
	}
	s.releaseImage(rich.term.attach[0])
}

// The resident host's tasks run on this computer, another device's do not.
func TestEmulatorOnResidentHost(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := openWorkspace(s, "emulator-host")
	s.mu.Lock()
	s.hostID, s.remote.activeID = "host", "host"
	if why := s.emulatorShotBlocked(nil); why != "" {
		t.Error(why)
	}
	if err := s.attachEmulatorShot(v, nil, []byte("png")); err != nil {
		t.Error(err)
	}
	// What the message then carries is a copy the host can read.
	text, err := s.withAttachments(&v.draft, "看图")
	if _, files := splitAttachments(text); err != nil || len(files) != 1 {
		t.Error(text, err)
	}
	s.mu.Unlock()
	t.Setenv("PATH", t.TempDir())
	railOpen(t, tt, "模拟器")
	tt.Frame()
	s.mu.Lock()
	if shownEmulator(s) == nil {
		t.Error("no emulator pane on the resident host")
	}
	shownEmulator(s).detach()
	s.remote.activeID = "another"
	if s.emulatorHere() || s.emulatorShotBlocked(nil) == "" {
		t.Error("offered for another device")
	}
	s.mu.Unlock()
}

func TestEmulatorSaveScreenshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	for _, data := range []string{"first picture", "second"} { // the dialog confirmed replacing it
		if err := writeScreenshot(path, []byte(data)); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != data {
			t.Fatalf("%q", b)
		}
	}
	if writeScreenshot(filepath.Join(dir, "a"), []byte("x")) == nil {
		t.Fatal("replaced a file nobody confirmed")
	}
	if err := writeScreenshot(filepath.Join(dir, "b"), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.png")); err != nil {
		t.Fatal(err)
	}
}
