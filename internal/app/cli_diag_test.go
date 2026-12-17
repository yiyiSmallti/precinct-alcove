package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"archive/zip"
	"io"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func TestDiagnosticsExportWithExpiredAccounts(t *testing.T) {
	a := invApp(t)
	past := time.Now().Add(-time.Hour).UnixMilli()
	if err := a.CLI.AddAuth(cliusage.Claude, "imported", "", "expired-access-fixture", "", past); err != nil {
		t.Fatal(err)
	}
	if err := a.CLI.AddAuth(cliusage.Claude, "browser", "", "browser-access-fixture", "browser-refresh-fixture", past); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Layout.Logs(), 0700); err != nil {
		t.Fatal(err)
	}
	line := "saw expired-access-fixture browser-access-fixture browser-refresh-fixture\n"
	if err := os.WriteFile(filepath.Join(a.Layout.Logs(), "alcove.log"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := a.ExportDiagnostics(t.Context(), &out); err != nil {
		t.Fatal("expired account blocked the export", err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		r.Close()
		found = found || strings.Contains(string(b), "saw ")
		for _, secret := range []string{"expired-access-fixture", "browser-access-fixture", "browser-refresh-fixture"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatal("token left in", f.Name)
			}
		}
	}
	if !found {
		t.Fatal("log missing from the package")
	}
}
