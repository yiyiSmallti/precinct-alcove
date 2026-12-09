//go:build e2e

// ADR 0017 第 2 期: a window of the resident host installs a plugin package
// from a file into the host: the host checks it again itself and installs
// it; an unsigned package is refused there.
package e2e

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestHostInstallsPluginFile(t *testing.T) {
	work := shortTemp(t)
	ctx := context.Background()
	pub, priv, _ := ed25519.GenerateKey(nil)
	cfg := app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.16", TrustedKeys: []ed25519.PublicKey{pub},
		Secrets: credentials.FileSecrets{Dir: filepath.Join(work, "secrets")}}
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.ServeWindows(ctx); err != nil {
		t.Fatal(err)
	}
	rc, err := app.DialHost(ctx, cfg.DataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	pack := slashPack(t, work, priv)
	// Unsigned: the host's check says so, and it does not install.
	unsigned := pack + ".unsigned.tgz"
	b, _ := os.ReadFile(pack)
	os.WriteFile(unsigned, b, 0o600)
	var bad mesh.PluginPrepared
	if err := rc.Call(ctx, mesh.MethodPluginPrepareFile, map[string]string{"path": unsigned}, &bad); err == nil && bad.Plan.OK() {
		t.Fatal("the host passed an unsigned package")
	}
	if err := rc.Call(ctx, mesh.MethodPluginInstallFile, map[string]string{"token": bad.Token}, nil); err == nil {
		t.Fatal("the host installed an unsigned package")
	}
	// Signed: checked by the host, then installed by the digest it showed.
	var prep mesh.PluginPrepared
	if err := rc.Call(ctx, mesh.MethodPluginPrepareFile, map[string]string{"path": pack}, &prep); err != nil || !prep.Plan.OK() || prep.Plan.Package == nil || prep.Plan.Package.Name != slashPlugin {
		t.Fatalf("prepare: %v %+v", err, prep.Plan.Problems)
	}
	if err := rc.Call(ctx, mesh.MethodPluginInstallFile, map[string]string{"token": "0000"}, nil); err == nil {
		t.Fatal("installed a digest the host never checked")
	}
	var res struct {
		Name string `json:"name"`
	}
	if err := rc.Call(ctx, mesh.MethodPluginInstallFile, map[string]string{"token": prep.Token}, &res); err != nil || res.Name != slashPlugin {
		t.Fatalf("install: %v %+v", err, res)
	}
	list, _ := a.Plugins.List()
	found := false
	for _, p := range list {
		found = found || p.Name == slashPlugin
	}
	if !found {
		t.Fatalf("not installed in the host: %+v", list)
	}
}
