package speech

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// modelServer serves body as model "m" of a one-model catalog, over TLS as
// the real one is.
func modelServer(t *testing.T, body []byte, serve http.HandlerFunc) *Downloader {
	t.Helper()
	if serve == nil {
		serve = func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "m.bin", time.Time{}, bytes.NewReader(body))
		}
	}
	srv := httptest.NewTLSServer(serve)
	t.Cleanup(srv.Close)
	d := NewDownloader(t.TempDir(), srv.Client())
	sum := sha256.Sum256(body)
	d.Catalog = []ModelSpec{{ID: "m", Name: "M", Filename: "m.bin", URL: srv.URL + "/m.bin", SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}}
	return d
}

func status(t *testing.T, d *Downloader) ModelStatus {
	t.Helper()
	st, ok := d.Status("m")
	if !ok {
		t.Fatal("no model m")
	}
	return st
}

func TestDownloadResumesAndInstalls(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 50_000)
	d := modelServer(t, body, nil)
	if st := status(t, d); st.Status != ModelNotDownloaded {
		t.Fatalf("before: %+v", st)
	}
	path := ModelPath(d.ModelsDir, d.Catalog[0])
	os.WriteFile(path+".partial", body[:1000], 0o600)
	if err := d.Download(t.Context(), "m", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatal("the installed file is not the model")
	}
	if st := status(t, d); st.Status != ModelReady || st.Path != path {
		t.Fatalf("after: %+v", st)
	}
	if got, err := d.Verify(t.Context(), "m"); err != nil || got != path {
		t.Fatalf("Verify = %q, %v", got, err)
	}
	if err := d.Delete("m"); err != nil || status(t, d).Status != ModelNotDownloaded {
		t.Fatalf("Delete: %v", err)
	}
}

// A file cut short is not ready, and one changed in place is caught before
// it is used.
func TestDamagedModelIsNotUsed(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 1000)
	d := modelServer(t, body, nil)
	path := ModelPath(d.ModelsDir, d.Catalog[0])
	os.WriteFile(path, body[:100], 0o600)
	if st := status(t, d); st.Status != ModelError || st.Error == "" {
		t.Fatalf("a truncated file: %+v", st)
	}
	if _, err := d.Verify(t.Context(), "m"); !errors.Is(err, errDamaged) {
		t.Fatalf("Verify of a truncated file: %v", err)
	}
	bad := bytes.Clone(body)
	bad[7] ^= 1
	os.WriteFile(path, bad, 0o600)
	d.errs = map[string]string{}
	if _, err := d.Verify(t.Context(), "m"); !errors.Is(err, errDamaged) {
		t.Fatalf("Verify of a changed file: %v", err)
	}
	if st := status(t, d); st.Status != ModelError {
		t.Fatalf("after Verify: %+v", st)
	}
	if err := d.Download(t.Context(), "m", nil); err != nil || status(t, d).Status != ModelReady {
		t.Fatalf("downloading again: %v, %+v", err, status(t, d))
	}
}

// Cancelling while the digest is read leaves nothing installed.
func TestCancelWhileVerifying(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 1_000_000)
	d := modelServer(t, body, nil)
	err := d.Download(t.Context(), "m", func(st ModelStatus) {
		if st.Status == ModelVerifying {
			d.Cancel("m")
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	left, _ := os.ReadDir(d.ModelsDir)
	if len(left) != 0 || status(t, d).Status != ModelNotDownloaded {
		t.Fatalf("left %v, %+v", left, status(t, d))
	}
}

// A download that cannot be put in place, or is not the model, leaves the
// one installed before.
func TestFailedReplaceKeepsTheOldFile(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 1000)
	d := modelServer(t, body, func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("wrong"), 1000))
	})
	path := ModelPath(d.ModelsDir, d.Catalog[0])
	os.WriteFile(path, body, 0o600)
	if err := d.Download(t.Context(), "m", nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatal("the old model is gone after a bad download")
	}

	// A directory in the way fails the rename on every system.
	d = modelServer(t, body, nil)
	path = ModelPath(d.ModelsDir, d.Catalog[0])
	os.MkdirAll(filepath.Join(path, "keep"), 0o700)
	if err := d.Download(t.Context(), "m", nil); err == nil {
		t.Fatal("installed over a directory")
	}
	if _, err := os.Stat(filepath.Join(path, "keep")); err != nil {
		t.Fatal("what was there was deleted")
	}
}

func TestDownloadGivesUpOnTooMuch(t *testing.T) {
	body := []byte("model")
	d := modelServer(t, body, func(w http.ResponseWriter, r *http.Request) { w.Write(make([]byte, 1<<20)) })
	if err := d.Download(t.Context(), "m", nil); !errors.Is(err, errTooLong) {
		t.Fatalf("err = %v", err)
	}
	if left, _ := os.ReadDir(d.ModelsDir); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// A transfer that stalls is taken up again where it stopped.
func TestStalledDownloadGoesOn(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 1000)
	d := modelServer(t, body, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Write(body[:2000])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "m.bin", time.Time{}, bytes.NewReader(body))
	})
	d.Idle = 200 * time.Millisecond
	if err := d.Download(t.Context(), "m", nil); err != nil || status(t, d).Status != ModelReady {
		t.Fatalf("err = %v, %+v", err, status(t, d))
	}
}

func TestInstallEngineUnpacksOnlyTheCommand(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range []string{"Release/whisper-cli.exe", "Release/whisper.dll", "Release/ggml-base.dll", "Release/SDL2.dll", "Release/server.exe", "../../evil/ggml.dll"} {
		w, _ := z.Create(name)
		w.Write([]byte(name))
	}
	z.Close()
	root := t.TempDir()
	d := modelServer(t, buf.Bytes(), nil)
	d.ModelsDir = filepath.Join(root, "bin")
	if err := installEngine(t.Context(), root, d, d.Catalog[0], nil); err != nil {
		t.Fatal(err)
	}
	bin, err := FindWhisperBinary("", root)
	if err != nil || bin != EnginePath(root) {
		t.Fatalf("FindWhisperBinary = %q, %v", bin, err)
	}
	var names []string
	filepath.WalkDir(root, func(p string, e os.DirEntry, _ error) error {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
		return nil
	})
	if got := strings.Join(names, " "); got != "ggml-base.dll ggml.dll whisper-cli.exe whisper.dll" {
		t.Fatalf("unpacked %s", got)
	}
}

func TestEngineDownloads(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		spec, ok := engineFor("windows", arch)
		if !ok || len(spec.SHA256) != 64 || spec.SizeBytes == 0 || !strings.HasPrefix(spec.URL, "https://github.com/ggml-org/whisper.cpp/") {
			t.Errorf("windows/%s: %+v", arch, spec)
		}
		if err := NewDownloader(t.TempDir(), nil).validateURL(spec.URL); err != nil {
			t.Error(err)
		}
	}
	if _, ok := engineFor("darwin", "arm64"); ok {
		t.Error("whisper.cpp publishes no command for macOS")
	}
	for _, m := range Catalog {
		if err := NewDownloader(t.TempDir(), nil).validateURL(m.URL); err != nil {
			t.Error(err)
		}
	}
}
