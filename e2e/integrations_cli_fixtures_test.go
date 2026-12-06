//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func gitlabRead(ctx context.Context, data, dir string, status func() error) error {
	testHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if q.Method != http.MethodGet || q.Header.Get("Private-Token") != "e2e-local-placeholder" {
			http.Error(w, "expected an authenticated read", http.StatusUnauthorized)
			return
		}
		switch q.URL.Path {
		case "/api/v4/user":
			io.WriteString(w, `{"id":1,"username":"managed-cli-e2e","name":"Alcove E2E"}`)
		case "/api/v4/projects":
			io.WriteString(w, `[{"id":42,"name":"Self-managed test project","path_with_namespace":"e2e/sample"}]`)
		default:
			http.NotFound(w, q)
		}
	}))
	defer testHost.Close()
	apiHost := strings.TrimPrefix(testHost.URL, "http://")
	const host = "gitlab.example.test"
	_, binary, err := managedPath(data, "gitlab")
	if err != nil {
		return err
	}
	config := filepath.Join(data, "managed-cli", "gitlab", "config")
	run := func(stdin io.Reader, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GLAB_CONFIG_DIR="+config, "CI=true", "NO_COLOR=1")
		cmd.Stdin = stdin
		return cmd.CombinedOutput()
	}
	if out, err := run(strings.NewReader("e2e-local-placeholder\n"), "auth", "login", "--hostname", host, "--api-host", apiHost, "--api-protocol", "http", "--git-protocol", "http", "--stdin"); err != nil {
		return fmt.Errorf("self-managed stub login: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	out, err := run(nil, "api", "projects", "--hostname", host)
	if err != nil {
		return fmt.Errorf("self-managed stub query: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "Self-managed test project") {
		return fmt.Errorf("self-managed stub returned no expected project")
	}
	return status()
}

type cliVariant struct {
	path, label, failure, pinned string
}

func cliFixturePackages(t *testing.T, cliRepo, work string, key ed25519.PrivateKey) []cliVariant {
	t.Helper()
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/changed":
			io.WriteString(w, "changed archive content")
		case "/interrupted":
			w.Header().Set("Content-Length", "4096")
			io.WriteString(w, "truncated archive")
		default:
			http.NotFound(w, q)
		}
	}))
	t.Cleanup(stub.Close)
	src := filepath.Join(cliRepo, "releases.json")
	original, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}

	dovetailDir := os.Getenv("DOVETAIL_DIR")
	if dovetailDir == "" {
		dovetailDir = filepath.Join(filepath.Dir(cliRepo), "precinct-dovetail")
	}
	dovetail := filepath.Join(work, "fixture-dovetail")
	if runtime.GOOS == "windows" {
		dovetail += ".exe"
	}
	buildPack := exec.Command("go", "build", "-o", dovetail, "./registry/cli")
	buildPack.Dir = dovetailDir
	if out, err := buildPack.CombinedOutput(); err != nil {
		t.Fatalf("build Dovetail packaging CLI: %v: %s", err, out)
	}

	var variants []cliVariant
	for i, want := range []struct{ path, label, failure string }{
		{"/changed", "下载内容摘要不符", "SHA-256"},
		{"/interrupted", "下载中断", "could not save the release download"},
	} {
		var manifests map[string]struct {
			Version string                       `json:"version"`
			Assets  map[string]map[string]string `json:"assets"`
		}
		if err := json.Unmarshal(original, &manifests); err != nil {
			t.Fatal(err)
		}
		gh := manifests["github"]
		gh.Version = fmt.Sprintf("999.0.%d-e2e", i+1)
		platform := runtime.GOOS + "-" + runtime.GOARCH
		gh.Assets[platform]["url"] = stub.URL + want.path
		manifests["github"] = gh
		dir := filepath.Join(work, fmt.Sprintf("fixture-%d", i))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		lock := filepath.Join(dir, "releases.json")
		writeTestJSON(t, lock, manifests)
		overlay := filepath.Join(dir, "overlay.json")
		writeTestJSON(t, overlay, map[string]any{"Replace": map[string]string{src: lock}})
		// Never a released version: the plugin store keeps one archive per
		// version, so a fixture named like the installed package is refused.
		version := fmt.Sprintf("0.0.%d-e2e", i+1)
		run := func(name string, args ...string) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = cliRepo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build CLI test fixture: %v: %s", err, out)
			}
		}
		run("node", "bundle/stage.mjs", dir, version, "github")
		bin := "managed-cli-darwin"
		if runtime.GOOS == "windows" {
			bin = "managed-cli.exe"
		}
		pkgDir := filepath.Join(dir, "github-cli")
		run("go", "build", "-overlay", overlay, "-trimpath", "-ldflags", "-X main.providerID=github -X main.version="+version,
			"-o", filepath.Join(pkgDir, "bin", bin), ".")
		// Dovetail restores executable bits stripped by pnpm pack.
		manifestPath := filepath.Join(pkgDir, "package.json")
		content, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var manifest map[string]any
		if err := json.Unmarshal(content, &manifest); err != nil {
			t.Fatal(err)
		}
		manifest["alcove"].(map[string]any)["sidecar"] = map[string]string{runtime.GOOS: "bin/" + bin}
		writeTestJSON(t, manifestPath, manifest)
		pack := exec.Command(dovetail, "pack", pkgDir, "-o", dir)
		if out, err := pack.CombinedOutput(); err != nil {
			t.Fatalf("pack CLI test fixture: %v: %s", err, out)
		}
		tgz := filepath.Join(dir, "precinct-github-cli-"+version+".tgz")
		signature, err := sig.Sign(tgz, key)
		if err == nil {
			err = os.WriteFile(tgz+".sig", []byte(signature), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		variants = append(variants, cliVariant{tgz, want.label, want.failure, gh.Version})
	}
	return variants
}

func writeTestJSON(t *testing.T, path string, value any) {
	t.Helper()
	b, err := json.Marshal(value)
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}
