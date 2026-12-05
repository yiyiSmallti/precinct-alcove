//go:build !windows

package host

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func invTgz(t *testing.T, path, manifest string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "package/package.json", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(manifest))})
	tw.Write([]byte(manifest))
	tw.Close()
	gz.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// INV-HOST-1：Prepare 的签名检查不可绕过（AllowUnsigned=false）：
// 缺 .sig、空 .sig、别的包的 .sig、不受信任密钥、签名后改包，一律在 "signature" 步失败；
// 有效签名通过并记下密钥下标。签名绑定的是 Prepare 私有快照的摘要（Plan.SHA256）。
func TestInvPrepareSignatureGate(t *testing.T) {
	dir := t.TempDir()
	seed := make([]byte, 32)
	seed[0] = 7
	priv := ed25519.NewKeyFromSeed(seed)
	seed[0] = 8
	stranger := ed25519.NewKeyFromSeed(seed)
	h := &Host{Dir: filepath.Join(dir, "plugins"), AlcoveVersion: "0.1.0", GOOS: "linux",
		TrustedKeys: []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}}

	a, b := filepath.Join(dir, "a.tgz"), filepath.Join(dir, "b.tgz")
	invTgz(t, a, `{"name":"inv-a","version":"1.0.0","alcove":{"protocol":1,"host":"*"}}`)
	invTgz(t, b, `{"name":"inv-b","version":"1.0.0","alcove":{"protocol":1,"host":"*"}}`)
	sigA, _ := sig.Sign(a, priv)
	sigB, _ := sig.Sign(b, priv)
	sigStranger, _ := sig.Sign(a, stranger)

	mustFail := func(what string) {
		t.Helper()
		_, err := h.Prepare(context.Background(), a)
		var se *StepError
		if !errors.As(err, &se) || se.Step != "signature" {
			t.Errorf("%s: Prepare = %v, want a signature failure", what, err)
		}
	}
	mustFail("no .sig")
	os.WriteFile(a+".sig", nil, 0o644)
	mustFail("empty .sig")
	os.WriteFile(a+".sig", []byte(sigB), 0o644)
	mustFail("signature of another package")
	os.WriteFile(a+".sig", []byte(sigStranger), 0o644)
	mustFail("untrusted key")

	os.WriteFile(a+".sig", []byte(sigA), 0o644)
	plan, err := h.Prepare(context.Background(), a)
	if err != nil || plan.SignedBy != 0 {
		t.Fatalf("valid signature: %v, %+v", err, plan)
	}
	d, _ := sig.Digest(plan.Path)
	if want, _ := sig.Digest(a); !bytes.Equal(d, want) {
		t.Fatal("snapshot differs from the signed bytes")
	}
	h.Discard(plan)

	raw, _ := os.ReadFile(a)
	raw[len(raw)-1] ^= 1
	os.WriteFile(a, raw, 0o644)
	mustFail("package changed after signing")
}
