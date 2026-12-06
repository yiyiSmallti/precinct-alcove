//go:build e2e

// The six CLI plugins from the public, first-party signed market index
// (ALCOVE_CLI_OFFICIAL_INDEX), installed and updated one by one through the
// shipped Dovetail market (ALCOVE_CLI_OFFICIAL_MARKET_TGZ), on a real
// Alcove core with Index. Writes e2e/report/official-cli-market.md.
//
// Ways this can fail, each checked below:
//   - the index does not list a plugin with its own install button;
//   - installing one asks for, or changes, another plugin, installs a
//     version other than the newest this Alcove takes, or one signed by
//     another key, or outside the workspace's personal profile;
//   - an older package installed beside it shows no update, or updating
//     does not replace it in place.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Masterminds/semver/v3"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

// newestListed is, by plugin, the newest version the market index at index
// (an https URL of index.json, or a folder holding one) lists for an Alcove
// of version host.
func newestListed(t *testing.T, index, host string) map[string]string {
	t.Helper()
	var raw []byte
	var err error
	if strings.HasPrefix(index, "https://") || strings.HasPrefix(index, "http://") {
		var res *http.Response
		if res, err = http.Get(index); err == nil {
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: %s", index, res.Status)
			}
			raw, err = io.ReadAll(res.Body)
		}
	} else {
		raw, err = os.ReadFile(filepath.Join(index, "index.json"))
	}
	if err != nil {
		t.Fatal(err)
	}
	var idx struct {
		Plugins []struct {
			Name     string
			Versions []struct {
				Version string
				Alcove  struct{ Host string }
			}
		}
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range idx.Plugins {
		var best *semver.Version
		for _, v := range p.Versions {
			sv, err := semver.NewVersion(v.Version)
			if ok, _ := pkg.Satisfies(host, v.Alcove.Host); err == nil && ok && (best == nil || sv.GreaterThan(best)) {
				best, out[p.Name] = sv, v.Version
			}
		}
	}
	return out
}

func TestOfficialCLIMarket(t *testing.T) {
	index := os.Getenv("ALCOVE_CLI_OFFICIAL_INDEX")
	if index == "" {
		t.Skip("set ALCOVE_CLI_OFFICIAL_INDEX to the public signed market index")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("the official CLI plugins support macOS and Windows")
	}
	market := os.Getenv("ALCOVE_CLI_OFFICIAL_MARKET_TGZ")
	if market == "" {
		t.Fatal("set ALCOVE_CLI_OFFICIAL_MARKET_TGZ to a first-party signed Dovetail package")
	}
	raw, err := os.ReadFile(os.Getenv("ALCOVE_CLI_FIRST_PARTY_PUB"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := sig.ParsePublicKey(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	const firstPartyKeyIndex = 0
	fixturePub, fixturePriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	// What the market should install: ALCOVE_CLI_OFFICIAL_VERSION for all
	// six, else each one's newest the index lists for this Alcove.
	want := newestListed(t, index, alcoveVersion)
	if v := os.Getenv("ALCOVE_CLI_OFFICIAL_VERSION"); v != "" {
		for _, provider := range managedCLI {
			want["@precinct/"+provider+"-cli"] = v
		}
	}
	const fixtureVersion = "0.0.0-e2e"

	ctx := t.Context()
	work := shortTemp(t)
	report := &report{t: t, title: "Alcove 正式 CLI 市场安装与更新验收（Index）", file: "official-cli-market.md"}
	defer report.write(fmt.Sprintf("Alcove %s · Index · %s/%s · %s · %s", alcoveVersion, runtime.GOOS, runtime.GOARCH, index, time.Now().UTC().Format(time.RFC3339)))

	data := filepath.Join(work, "data")
	ui := &pages{m: map[string]string{}}
	confirm := &confirmer{}
	a := testApp(t, work, app.Config{
		DataDir:     data,
		TrustedKeys: []ed25519.PublicKey{key, fixturePub}, Secrets: &memSecrets{m: map[string][]byte{}},
		SidecarUI: ui, ConfirmInstall: confirm.confirm, Preinstall: []string{market},
	})
	defer a.Close()
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+data)
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(work, "workspace")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace, err := a.CreateWorkspace(ctx, "公开市场验收", dir)
	if err != nil {
		t.Fatal(err)
	}

	action := func(act string, values map[string]any) error {
		payload, _ := json.Marshal(map[string]any{"values": values})
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return a.Sidecars.UIAction(call, marketPlugin, "market", act, payload)
	}
	label := func(plugin string) string {
		var page struct {
			Sections []struct {
				Fields []struct{ ID, Label string }
			}
		}
		if json.Unmarshal([]byte(ui.get(marketPlugin+"#market")), &page) != nil {
			return ""
		}
		for _, section := range page.Sections {
			for _, field := range section.Fields {
				if field.ID == "install:"+plugin {
					return field.Label
				}
			}
		}
		return ""
	}
	versions := func() map[string]string {
		installed, err := a.Plugins.List()
		if err != nil {
			t.Fatal(err)
		}
		result := make(map[string]string, len(installed))
		for _, item := range installed {
			if !item.Incomplete {
				result[item.Name] = item.Version
			}
		}
		return result
	}
	allHave := func(want string) bool {
		for _, provider := range managedCLI {
			if label("@precinct/"+provider+"-cli") != want {
				return false
			}
		}
		return true
	}
	if err := waitFor(func() bool { return ui.get(marketPlugin+"#market") != "" }, time.Minute); err != nil {
		t.Fatal(err)
	}
	err = action("submit", map[string]any{"index": index})
	if err == nil {
		err = waitFor(func() bool { return allHave("安装") }, time.Minute)
	}
	report.step("正式 HTTPS 索引列出六个独立的安装按钮", err, "")
	if err != nil {
		t.Log(ui.get(marketPlugin + "#market"))
		return
	}

	checkOne := func(plugin, wantedLabel, previous string) error {
		version := want[plugin]
		if version == "" {
			return fmt.Errorf("the index lists no %s for Alcove %s", plugin, alcoveVersion)
		}
		if got := label(plugin); got != wantedLabel {
			return fmt.Errorf("%s button = %q, want %q", plugin, got, wantedLabel)
		}
		before := versions()
		if before[plugin] != previous {
			return fmt.Errorf("%s previous version = %q, want %q", plugin, before[plugin], previous)
		}
		number := confirm.count()
		if err := action("install:"+plugin, nil); err != nil {
			return err
		}
		if err := waitFor(func() bool {
			return versions()[plugin] == version && label(plugin) == "" && ui.get(plugin+"#cli") != ""
		}, 90*time.Second); err != nil {
			st, _ := a.Sidecars.Status(plugin)
			return fmt.Errorf("%w, sidecar %s: %s; market: %s", err, st.State, st.LastError, ui.get(marketPlugin+"#market"))
		}
		want := marketPlugin + " asks " + plugin + " " + version
		if previous != "" {
			want += " replacing " + previous
		}
		if confirm.count() != number+1 || confirm.last() != want {
			return fmt.Errorf("unexpected install confirmation: %s", confirm.last())
		}
		before[plugin] = version
		if !maps.Equal(before, versions()) {
			return errors.New("another plugin changed during the operation")
		}
		installed, err := a.Plugins.List()
		if err != nil {
			return err
		}
		for _, item := range installed {
			if item.Name == plugin && item.SignedBy != firstPartyKeyIndex {
				return fmt.Errorf("the market installed %s with an unexpected signer", plugin)
			}
		}
		return installedFor(a, workspace, plugin)
	}

	for _, provider := range managedCLI {
		plugin := "@precinct/" + provider + "-cli"
		err = checkOne(plugin, "安装", "")
		report.step(plugin+" 单独安装", err, want[plugin])
		if err != nil {
			return
		}
	}

	for _, provider := range managedCLI {
		plugin := "@precinct/" + provider + "-cli"
		if err := a.UninstallPlugin(ctx, plugin); err != nil {
			t.Fatal(err)
		}
		fixture := pack(t, work, fixtureVersion, nil, func(pj map[string]any) {
			pj["name"] = plugin
			al := pj["alcove"].(map[string]any)
			delete(al, "sidecar")
			delete(al, "ui")
			delete(al, "capabilities")
		})
		signature, err := sig.Sign(fixture, fixturePriv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixture+".sig", []byte(signature), 0o600); err != nil {
			t.Fatal(err)
		}
		plan, err := a.Plugins.Prepare(ctx, fixture)
		if err != nil {
			t.Fatal(err)
		}
		if !plan.OK() {
			t.Fatalf("isolated old package rejected: %v", plan.Problems)
		}
		if _, err := a.InstallPlugin(ctx, plan); err != nil {
			t.Fatal(err)
		}
	}
	err = action("refresh", nil)
	if err == nil {
		err = waitFor(func() bool { return allHave("更新") }, time.Minute)
	}
	report.step("预装旧版测试包后，市场分别显示六个更新按钮", err, "旧版本只在隔离验收目录中使用")
	if err != nil {
		t.Log(ui.get(marketPlugin + "#market"))
		return
	}
	for _, provider := range managedCLI {
		plugin := "@precinct/" + provider + "-cli"
		err = checkOne(plugin, "更新", fixtureVersion)
		report.step(plugin+" 单独更新", err, fixtureVersion+" → "+want[plugin])
		if err != nil {
			return
		}
	}
}
