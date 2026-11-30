//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func TestMarketDefault(t *testing.T) {
	marketPackage := os.Getenv("ALCOVE_E2E_SIGNED_MARKET")
	publicKey := os.Getenv("ALCOVE_E2E_MARKET_PUBLIC_KEY")
	if marketPackage == "" || publicKey == "" {
		t.Skip("set ALCOVE_E2E_SIGNED_MARKET and ALCOVE_E2E_MARKET_PUBLIC_KEY to the shipped Dovetail package and its public key")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("the shipped market sidecar supports macOS and Windows")
	}
	raw, err := os.ReadFile(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := sig.ParsePublicKey(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}

	const index = "https://yiyismallti.github.io/alcove-releases/plugins/index.json"
	names := []string{"github", "gitlab", "feishu", "wecom", "tmeet", "dingtalk"}
	ctx := t.Context()
	work := shortTemp(t)
	dsh := testCLI(t, work)
	bridge, err := packDir(filepath.Join("..", "bridge"), work)
	if err != nil {
		t.Fatal(err)
	}
	ver, err := dsh.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := &report{t: t, title: "Alcove 默认插件市场验收", file: "market-default.md"}
	defer r.write(fmt.Sprintf("dsh %s · %s/%s · %s", ver, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	var customCalls atomic.Int64
	custom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		customCalls.Add(1)
		http.Error(w, "custom source unavailable", http.StatusServiceUnavailable)
	}))
	defer custom.Close()

	checkDefault := func(data string, seed string) error {
		ui := &pages{m: map[string]string{}}
		cfg := app.Config{
			DataDir: data, AlcoveVersion: "0.1.3",
			Node: dsh.Node, DSHBin: dsh.Bin, ToolDirs: dsh.ToolDirs, BridgeTgz: bridge,
			TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
			SidecarUI: ui, Preinstall: []string{marketPackage},
		}
		if seed != "" {
			previous := cfg
			previous.AlcoveVersion = "0.1.2"
			old, err := app.New(previous)
			if err != nil {
				return err
			}
			// Establish the previous app's installed package on disk without
			// starting the sidecar or supplying any effective default.
			plan, err := old.Plugins.Prepare(ctx, marketPackage)
			if err != nil {
				return err
			}
			if !plan.OK() {
				return fmt.Errorf("previous package preflight: %v", plan.Problems)
			}
			if _, err := old.Plugins.Install(ctx, plan); err != nil {
				return err
			}
			saved := &sidecar.Settings{Dir: old.Layout.PluginSettings()}
			if err := saved.Write(marketPlugin, json.RawMessage(seed)); err != nil {
				return err
			}
		}
		a, err := app.New(cfg)
		if err != nil {
			return err
		}
		defer a.Close()
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+data)
		if err = a.Start(ctx); err != nil {
			return err
		}
		page := func() string { return ui.get(marketPlugin + "#market") }
		allOffered := func() bool {
			p := page()
			if !strings.Contains(p, index) {
				return false
			}
			for _, name := range names {
				if !strings.Contains(p, `"id":"install:@precinct/`+name+`-cli"`) {
					return false
				}
			}
			return true
		}
		if strings.Contains(seed, custom.URL) {
			if err := waitFor(func() bool { return customCalls.Load() > 0 && strings.Contains(page(), custom.URL) }, 30*time.Second); err != nil {
				return fmt.Errorf("custom source did not take precedence: %w: %s", err, page())
			}
			if allOffered() {
				return fmt.Errorf("catalog used the official source despite custom configuration")
			}
			raw, err := (&sidecar.Settings{Dir: a.Layout.PluginSettings()}).Read(marketPlugin)
			if err != nil || string(raw) != seed {
				return fmt.Errorf("custom settings changed on disk: %s, %v", raw, err)
			}
			if err := a.Sidecars.UIAction(ctx, marketPlugin, "market", "submit", json.RawMessage(`{"values":{"index":""}}`)); err != nil {
				return err
			}
		}
		if err := waitFor(allOffered, time.Minute); err != nil {
			st, _ := a.Sidecars.Status(marketPlugin)
			return fmt.Errorf("official catalog unavailable: %w: %s %s: %s", err, st.State, st.LastError, page())
		}
		saved, err := (&sidecar.Settings{Dir: a.Layout.PluginSettings()}).Read(marketPlugin)
		if err != nil {
			return err
		}
		if strings.Contains(string(saved), index) {
			return fmt.Errorf("effective default was written to the user's settings")
		}
		return nil
	}

	r.step("新装后直接显示正式索引的六个插件", checkDefault(filepath.Join(work, "fresh"), ""), "")
	r.step("旧版已安装 Dovetail，未设置地址时升级后直接显示六个插件", checkDefault(filepath.Join(work, "upgrade"), `{"index":"","other":true}`), "沿用旧版市场插件")
	customSeed, _ := json.Marshal(map[string]string{"index": custom.URL})
	r.step("升级保留自定义索引，清空后立即恢复正式索引", checkDefault(filepath.Join(work, "custom"), string(customSeed)), "")
}
