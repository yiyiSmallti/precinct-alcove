package hostlink

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestReleaseKeyIsTheUpdateKey(t *testing.T) {
	b, err := os.ReadFile("../../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ Updates struct{ PublicKey string } }
	if err = json.Unmarshal(b, &c); err != nil || c.Updates.PublicKey != releaseKey {
		t.Fatal(c.Updates.PublicKey, err)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	if _, err = ReleaseSigner(SignAsset(other, Asset{})); err == nil {
		t.Fatal("took a malformed key")
	}
}

// A mirror holds SHA256SUMS and the packages, so it can change both: only the
// signature says what Alcove published.
func TestMirrorCannotChangePackages(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	const name, old = "alcove-host-2.0.0-linux-amd64.tar.gz", "alcove-host-1.0.0-linux-amd64.tar.gz"
	for what, tc := range map[string]struct{ sum, sig string }{
		"changed package": {sum("evil"), SignAsset(key, Asset{Name: name, Sum: sum("good")})},
		"another key":     {sum("evil"), SignAsset(other, Asset{Name: name, Sum: sum("evil")})},
		"renamed package": {sum("old"), SignAsset(key, Asset{Name: old, Sum: sum("old")})},
		"no signature":    {sum("good"), ""},
		"garbage":         {sum("good"), "!"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "SHA256SUMS"):
				fmt.Fprintf(w, "%s  %s\n", tc.sum, name)
			case strings.HasSuffix(r.URL.Path, ".sig") && tc.sig != "":
				fmt.Fprint(w, tc.sig)
			default:
				http.NotFound(w, r)
			}
		}))
		rel := LatestRelease(srv.URL, t.TempDir())
		rel.Key = pub
		if a, err := rel.Find(t.Context(), "linux-amd64", ""); err == nil || !strings.Contains(err.Error(), "签名") {
			t.Errorf("%s: %v %v", what, a, err)
		}
		srv.Close()
	}
}
