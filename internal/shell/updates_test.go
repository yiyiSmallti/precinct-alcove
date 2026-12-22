package shell

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

type fakeUpdater struct {
	mu          sync.Mutex
	source      string
	prereleases bool
	release     *update.Release
	installed   bool
	relaunched  bool
	fail        int // Install fails this many times first
}

func (f *fakeUpdater) Enabled() bool { return true }

func (f *fakeUpdater) SetPrereleases(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prereleases = on
}

func (f *fakeUpdater) SetSource(base string) error {
	if base != "" {
		if _, err := update.NewMirror(base); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.source = base
	return nil
}

func (f *fakeUpdater) Check(context.Context) (*update.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.release, nil
}

func (f *fakeUpdater) Install(_ context.Context, progress func(done, total int64)) error {
	progress(50, 100)
	progress(100, 100)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail > 0 {
		f.fail--
		return errors.New("connection reset")
	}
	if f.release == nil {
		return errors.New("nothing to install")
	}
	f.installed = true
	return nil
}

func (f *fakeUpdater) Relaunch() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relaunched = true
}

func TestUpdates(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 2400)
	f := &fakeUpdater{}
	s.Version, s.Updater = "0.1.0", f
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	// Settings puts the sidebar away: its offer is looked for on 看板, and
	// the window goes back to settings after.
	inSidebar := func(fn func()) {
		t.Helper()
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
		tt.Frame()
		fn()
		s.mu.Lock()
		s.page = PageSettings
		s.mu.Unlock()
		tt.Frame()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartUpdates(ctx)
	until(t, tt, s, func() bool { return !s.updates.checked.IsZero() })
	if !tt.HasText("已是最新") {
		t.Fatalf("texts %q", tt.Texts())
	}

	// No button before there is something to restart into.
	if tt.HasText("重启更新到") || hasExact(tt, "重启更新") {
		t.Fatalf("restart offered with nothing downloaded: %q", tt.Texts())
	}
	inSidebar(func() {
		if tt.HasText("重启更新到") {
			t.Fatalf("restart offered with nothing downloaded: %q", tt.Texts())
		}
	})

	// A new version found is downloaded on its own; the sidebar and the
	// settings then offer the restart.
	f.mu.Lock()
	f.release = &update.Release{Version: "0.2.0", Notes: "- 修了托盘图标"}
	f.mu.Unlock()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.installed == "0.2.0" })
	if !tt.HasText("修了托盘图标") || !hasExact(tt, "重启更新") {
		t.Fatalf("texts %q", tt.Texts())
	}
	shot(t, tt, "update-ready")
	inSidebar(func() {
		if err := tt.Click("重启更新到 0.2.0"); err != nil {
			t.Fatal(err)
		}
	})
	f.mu.Lock()
	ok := f.installed && f.relaunched
	f.installed, f.relaunched = false, false
	f.mu.Unlock()
	if !ok {
		t.Fatal("not installed and relaunched")
	}

	// A download that fails says why, offers to try again, and tries again
	// by itself after RetryAfter.
	RetryAfter = 2 * time.Second // long enough to see the failure first, on a busy machine too
	defer func() { RetryAfter = 30 * time.Minute }()
	f.mu.Lock()
	f.release, f.fail = &update.Release{Version: "0.3.0"}, 1
	f.mu.Unlock()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.err != "" })
	if !tt.HasText("下载更新失败：connection reset") || !tt.HasText("重新下载") {
		t.Fatalf("failure not shown: %q", tt.Texts())
	}
	// The 0.2.0 already downloaded stays restartable meanwhile.
	inSidebar(func() {
		if !tt.HasText("重启更新到 0.2.0") {
			t.Fatalf("0.2.0 restart gone: %q", tt.Texts())
		}
	})
	until(t, tt, s, func() bool { return s.updates.installed == "0.3.0" })
	if tt.HasText("重新下载") {
		t.Fatalf("retry not done: %q", tt.Texts())
	}
	inSidebar(func() {
		if !tt.HasText("重启更新到 0.3.0") {
			t.Fatalf("retry not done: %q", tt.Texts())
		}
	})

	// 更新方式 set to 仅提示: a new version waits for 下载, and the setting is
	// saved; switched back to 自动下载, the waiting version downloads.
	if err := tt.Click("仅提示"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.ManualUpdates && st.UpdateMode == update.ModeNotify })
	f.mu.Lock()
	f.release = &update.Release{Version: "0.4.0"}
	f.mu.Unlock()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.release != nil && s.updates.release.Version == "0.4.0" })
	if s.updates.installing || s.updates.installed == "0.4.0" || !hasExact(tt, "下载") {
		t.Fatalf("downloaded with 自动下载更新 off: %q", tt.Texts())
	}
	shot(t, tt, "update-manual")
	if err := tt.Click("自动下载"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.installed == "0.4.0" })
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !st.ManualUpdates && st.UpdateMode == update.ModeAuto })

	// 更新源: a bad URL is refused and not saved; a mirror is saved and used.
	s.mu.Lock()
	s.updates.source = "http://example.com/rel"
	s.saveUpdateSource()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.updates.sourceErr != "" })
	if st, _ := s.App.Settings(); st.UpdateSource != "" {
		t.Fatalf("bad source saved: %q", st.UpdateSource)
	}
	s.mu.Lock()
	s.updates.source = "https://mirror.example.com/alcove/"
	s.saveUpdateSource()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.settings.UpdateSource != "" && s.updates.sourceErr == "" })
	f.mu.Lock()
	src := f.source
	f.mu.Unlock()
	if st, _ := s.App.Settings(); st.UpdateSource != "https://mirror.example.com/alcove/" || src != st.UpdateSource {
		t.Fatalf("saved %q, updater uses %q", st.UpdateSource, src)
	}
}

// hasExact reports whether a text on screen is exactly text (HasText also
// matches it inside a longer one).
func hasExact(tt *ui.Tester, text string) bool {
	for _, x := range tt.Texts() {
		if x == text {
			return true
		}
	}
	return false
}

// shot saves what tt shows into $ALCOVE_SCREENS as <name>-light.png, for
// reviewing the look; nothing without it.
func shot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		return
	}
	// Let animations (the switch's knob) finish on the tester's clock.
	tt.Advance(time.Second)
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name+"-light.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
