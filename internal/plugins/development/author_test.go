package development

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func TestExtensionSource(t *testing.T) {
	env := pkg.Env{GOOS: runtime.GOOS, AlcoveVersion: "1.0.0"}
	base := t.TempDir()
	dir := filepath.Join(base, "source")
	if err := Create(dir, "example"); err != nil {
		t.Fatal(err)
	}
	if err := Create(dir, "example"); err == nil {
		t.Fatal("overwrote existing folder")
	}
	if _, err := ReadDev(dir, env); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(base, "out.tgz")
	if _, err := Pack(dir, archive, env); err != nil {
		t.Fatal(err)
	}
	if _, err := Pack(dir, archive, env); err == nil {
		t.Fatal("overwrote archive")
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	h := &host.Host{GOOS: runtime.GOOS, Dir: filepath.Join(base, "plugins"), AlcoveVersion: env.AlcoveVersion, TrustedKeys: []ed25519.PublicKey{pub}}
	ctx := context.Background()
	if _, err := PrepareSource(ctx, h, dir, false); err == nil {
		t.Fatal("accepted unsigned install")
	}
	signed, err := sig.Sign(archive, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "alcove.sig"), []byte(signed), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareSource(ctx, h, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Install(ctx, plan); err != nil {
		t.Fatal(err)
	}
	list, err := h.List()
	if err != nil || len(list) != 1 || list[0].Contributes.Panels[0].ID != "home" || list[0].Source != "本地文件夹 · "+dir || list[0].SignedBy != 0 {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestExtensionSafety(t *testing.T) {
	for _, raw := range []string{"file:///tmp/p", "https://user:key@example.com/pub", "http://localhost/a", "https://host/p?t=1", "--upload-pack=evil", "ssh://git@host/pkg"} {
		if validGitURL(raw) {
			t.Fatal(raw)
		}
	}
	if !validGitURL("https://example.org/p/q.git") {
		t.Fatal("https")
	}
	dir := t.TempDir()
	for _, body := range []string{`"capabilities":["browser"]`, `"sidecar":{"node":"run.js"}`, `"contributes":{"commands":[{"id":"x","title":"x","action":"ui.action","target":"other"}]}`, `"contributes":{"keybindings":[{"command":"missing","key":"Mod+Shift+L"}]}`, `"contributes":{"shell":"foo"}`, `"contributes":{"pages":[{"id":"home","title":"x","entry":"index.html"}]}`} {
		raw := `{"name":"hello","version":"1.0.0","alcove":{"host":"*","protocol":1,"contributes":{},` + body + `}}`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDev(dir, pkg.Env{AlcoveVersion: "1.0.0"}); err == nil {
			t.Fatal(body)
		}
	}
}

// Keep the entire Git flow offline, including checkout and revision lookup.
func TestExtensionGitSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test Git executable uses a POSIX shell")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "source")
	if err := Create(dir, "git-sample"); err != nil {
		t.Fatal(err)
	}
	env := pkg.Env{GOOS: runtime.GOOS, AlcoveVersion: "1.0.0"}
	archive := filepath.Join(base, "plugin.tgz")
	if _, err := Pack(dir, archive, env); err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	signature, err := sig.Sign(archive, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(archive+".sig", []byte(signature), 0600); err != nil {
		t.Fatal(err)
	}
	git := `#!/bin/sh
set -eu
test "$GIT_ALLOW_PROTOCOL" = https
test "$GIT_CONFIG_GLOBAL" = /dev/null
test "$GIT_TERMINAL_PROMPT" = 0
test -z "${GIT_CONFIG_COUNT:-}"
case "$*" in
 *" clone "*)
  for target do :; done
  mkdir -p "$target"
  cp "$(dirname "$0")/plugin.tgz" "$(dirname "$0")/plugin.tgz.sig" "$target"
  ;;
 *"rev-parse --verify HEAD") printf '%040d\n' 1 ;;
 *) exit 1;;
esac
`
	if err = os.WriteFile(filepath.Join(base, "git"), []byte(git), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", base+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	h := &host.Host{GOOS: runtime.GOOS, Dir: filepath.Join(base, "plugins"), AlcoveVersion: env.AlcoveVersion, TrustedKeys: []ed25519.PublicKey{pub}}
	ctx := context.Background()
	plan, err := PrepareSource(ctx, h, "https://example.invalid/sample.git", true)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := h.Install(ctx, plan)
	if err != nil || rec.Source != "Git · https://example.invalid/sample.git @ 0000000000000000000000000000000000000001" || rec.Name != "git-sample" {
		t.Fatal(rec, err)
	}
}
