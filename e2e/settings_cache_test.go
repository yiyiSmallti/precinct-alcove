//go:build e2e

// Settings pages save the whole settings struct the window caches. Failure
// modes, written before the e2e:
//   - 更新方式 set to 仅提示 is saved, but the cached settings keep the old
//     value, so the next save from another page (network proxy) writes
//     automatic downloads back on;
//   - 防止睡眠 is saved to the file only, so that saving the 更新方式, or the
//     proxy, writes it back off;
//   - the switch still shows off while the file says on.
//
// Writes e2e/report/settings-cache.md.
package e2e

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

type idleUpdater struct{}

func (idleUpdater) Enabled() bool                                     { return true }
func (idleUpdater) SetSource(string) error                            { return nil }
func (idleUpdater) Check(context.Context) (*update.Release, error)    { return nil, nil }
func (idleUpdater) Install(context.Context, func(int64, int64)) error { return nil }
func (idleUpdater) Relaunch()                                         {}

func TestSettingsCache(t *testing.T) {
	work := shortTemp(t)
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	r := &report{t: t, title: "设置缓存：打开防止睡眠、关掉自动下载更新后再改别的设置", file: "settings-cache.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestSettingsCache$' -count=1 -v`。经 `shell.New` 的真实设置页点击：通用 → 防止睡眠（开）→ 更新方式 仅提示 → 网络代理 手动 → 保存，再读 `App.Settings()`。",
		runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed")
		}
		r.step(name, err, detail)
	}

	sh := shell.New(a)
	sh.Version, sh.Updater = "0.1.0", idleUpdater{}
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 2400)
	pump := func(what string, cond func() bool) bool {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return true
			}
		}
		check(what, false, "等待超时")
		return false
	}
	if !pump("设置页出现", func() bool { return tt.HasText("通用") }) {
		return
	}
	if err := tt.Click("通用"); err != nil {
		t.Fatal(err)
	}
	if !pump("更新设置出现", func() bool { return tt.HasText("仅提示") }) {
		return
	}
	if err := tt.Click("有任务在跑时不睡眠"); err != nil {
		t.Fatal(err)
	}
	awake := pump("防止睡眠已保存", func() bool { st, _ := a.Settings(); return st.KeepAwake })
	check("防止睡眠已保存", awake, "settings.json：KeepAwake=true")
	if err := tt.Click("仅提示"); err != nil {
		t.Fatal(err)
	}
	saved := pump("关掉自动下载更新已保存", func() bool { st, _ := a.Settings(); return st.ManualUpdates })
	check("关掉自动下载更新已保存", saved, "settings.json：ManualUpdates=true")

	st, _ := a.Settings()
	check("改更新方式不把防止睡眠改回关", st.KeepAwake, fmt.Sprintf("KeepAwake=%v", st.KeepAwake))

	const proxyURL = "http://127.0.0.1:7897"
	tt.Frame()
	if err := tt.Click("高级与诊断"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("手动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("代理地址"); err != nil {
		t.Fatal(err)
	}
	tt.Type(proxyURL)
	tt.Frame()
	if err := tt.Click("保存网络代理"); err != nil {
		t.Fatal(err)
	}
	pump("网络代理已保存", func() bool {
		st, _ := a.Settings()
		return st.NetworkProxy.Mode == "manual" && st.NetworkProxy.URL == proxyURL
	})
	// Let any reload settle before reading the file the last time.
	for i := 0; i < 20; i++ {
		tt.Frame()
		time.Sleep(15 * time.Millisecond)
	}
	st, err = a.Settings()
	check("之后保存网络代理不把自动下载改回开", err == nil && st.ManualUpdates && st.NetworkProxy.URL == proxyURL,
		fmt.Sprintf("ManualUpdates=%v，NetworkProxy=%s %s，err=%v", st.ManualUpdates, st.NetworkProxy.Mode, st.NetworkProxy.URL, err))
	check("之后保存网络代理不把防止睡眠改回关", st.KeepAwake, fmt.Sprintf("KeepAwake=%v", st.KeepAwake))
}
