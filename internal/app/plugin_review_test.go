package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/development"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func TestExtensionPreinstallConsent(t *testing.T) {
	data := t.TempDir()
	a, err := New(Config{DataDir: data, AlcoveVersion: "1.0.0", AllowUnsigned: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	dir := filepath.Join(data, "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	pack := func(version, permissions string) string {
		raw := `{"name":"test-review","version":"` + version + `","alcove":{"protocol":1,"host":"*","capabilities":` + permissions + `}}`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		tgz := filepath.Join(data, version+".tgz")
		if _, err := development.Pack(dir, tgz, pkg.Env{GOOS: runtime.GOOS, AlcoveVersion: "1.0.0"}); err != nil {
			t.Fatal(err)
		}
		return tgz
	}
	if ok, err := a.preinstallOne(ctx, pack("1.0.0", "[]")); !ok || err != nil {
		t.Fatal(err)
	}
	update := pack("1.1.0", `["browser"]`)
	if ok, err := a.preinstallOne(ctx, update); ok || err == nil {
		t.Fatal("headless permission escalation")
	}
	approved := false
	calls := 0
	a.cfg.ConfirmInstall = func(ctx context.Context, from string, p *host.Plan) bool {
		calls++
		if p.Replaces.Version != "1.0.0" || p.Package.Version != "1.1.0" || p.Package.Alcove.Capabilities[0] != "browser" {
			t.Fatal("wrong review")
		}
		return approved
	}
	if ok, _ := a.preinstallOne(ctx, update); ok {
		t.Fatal("installed after rejection")
	}
	approved = true
	if ok, err := a.preinstallOne(ctx, update); !ok || err != nil || calls != 2 {
		t.Fatal(ok, err, calls)
	}
}
