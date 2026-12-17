package shell

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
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
		s.activeEmulator.detach()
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
			p := s.activeEmulator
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
	if !strings.Contains(string(trace), "shell input tap 50 100") || !strings.Contains(string(trace), "shell input swipe 50 100") {
		t.Fatalf("touch failed: %s", trace)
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
	ctx := s.activeEmulator.ctx
	s.mu.Unlock()
	click("关闭「模拟器」")
	if ctx.Err() == nil || sideNow(t, s, v).emulator != nil {
		t.Fatal("attached after close")
	}
}
