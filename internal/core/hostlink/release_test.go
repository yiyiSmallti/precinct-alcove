package hostlink

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasePackage(t *testing.T) {
	body, hits := "package", 0
	pub, key, _ := ed25519.GenerateKey(nil)
	const name = "alcove-host-1.2.3-linux-amd64.tar.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/r/SHA256SUMS":
			fmt.Fprintf(w, "%064d  alcove-1.2.3-arm64.dmg\n%x  %s\n", 0, sha256.Sum256([]byte("package")), name)
		case "/r/" + name + ".sig":
			fmt.Fprint(w, SignAsset(key, Asset{Name: name, Sum: fmt.Sprintf("%x", sha256.Sum256([]byte("package")))}))
		case "/r/" + name:
			hits++
			fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	rel := VersionReleases(srv.URL+"/r/", "1.2.3", dir)
	rel.Key = pub
	asset, err := rel.Find(t.Context(), "linux-amd64", "1.2.3")
	if err != nil || asset.Name != name || asset.Version != "1.2.3" {
		t.Fatal(asset, err)
	}
	for _, miss := range [][2]string{{"linux-arm64", ""}, {"linux-amd64", "1.2.4"}} {
		if a, err := rel.Find(t.Context(), miss[0], miss[1]); err == nil {
			t.Error("found", a)
		}
	}
	// A download that does not match leaves nothing behind.
	body = "tampered"
	if _, err = rel.Download(t.Context(), asset); err == nil {
		t.Fatal("accepted a wrong file")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatal(left)
	}
	body = "package"
	old := filepath.Join(dir, "alcove-host-1.2.2-linux-amd64.tar.gz")
	other := filepath.Join(dir, "alcove-host-1.2.2-linux-arm64.tar.gz")
	os.WriteFile(old, nil, 0600)
	os.WriteFile(other, nil, 0600)
	for range 2 {
		path, err := rel.Download(t.Context(), asset)
		if b, _ := os.ReadFile(path); err != nil || string(b) != "package" {
			t.Fatal(string(b), err)
		}
	}
	if hits != 2 {
		t.Fatal("the intact copy was fetched again", hits)
	}
	if _, err = os.Stat(old); err == nil {
		t.Fatal("kept the old package")
	}
	if _, err = os.Stat(other); err != nil {
		t.Fatal("removed another platform's package")
	}
	if _, err = (Releases{Base: "http://example.com"}).Find(t.Context(), "linux-amd64", ""); err == nil {
		t.Fatal("plain http")
	}
	if LatestRelease("", dir).Base != releasePage+"/latest/download" || VersionReleases("", "1.2.3", dir).Base != releasePage+"/download/v1.2.3" {
		t.Fatal("release addresses")
	}
}
