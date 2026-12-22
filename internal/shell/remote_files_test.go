package shell

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// remoteFilesSetup pairs a window with a desktop whose workspace is a Git
// repository with one commit, and shows that desktop in the window.
func remoteFilesSetup(t *testing.T) (s *Shell, host *mesh.Manager, ws, dir string, wait func(func() bool)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // as the workspace keeps it
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Tester", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	git("init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"a.txt": "one\ntwo\n", "sub/b.txt": "hello needle\n"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "第一次")

	hostApp, err := app.New(app.Config{DataDir: t.TempDir(), AlcoveVersion: "0.1.0", Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	hostApp.TrashItem = func(p string) error { return os.Rename(p, filepath.Join(t.TempDir(), "gone")) }
	w, err := hostApp.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	host = newMeshNode(t, "desktop-B", "127.0.0.1:0")
	host.Handler = hostApp
	local := newMeshNode(t, "desktop-A", "")
	s = &Shell{App: &app.App{Mesh: local}}
	local.OnPeerConnected = s.OnMeshPeerConnected
	code, _, err := host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	rc, err := local.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	s.SwitchToDevice(rc.DeviceID)
	t.Cleanup(func() { s.SwitchToDevice("") })
	wait = func(pred func() bool) {
		t.Helper()
		for {
			s.mu.Lock()
			ok := pred()
			s.mu.Unlock()
			if ok {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("timeout")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait(func() bool {
		return clientAlive(s.remote.activeClient) && s.views[w.ID] != nil && s.remote.activeSnap != nil
	})
	return s, host, w.ID, dir, wait
}

func TestRemoteFilesEditAndHistory(t *testing.T) {
	s, _, ws, dir, wait := remoteFilesSetup(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.views[ws]
	if why := s.remoteFilesWhy(v); why != "" {
		t.Fatal(why)
	}
	if ro := s.remoteReadOnly(nil); ro != "" {
		t.Fatal("full control is read-only:", ro)
	}
	rv := s.remoteViewOf(v, nil)

	s.remoteList(rv)
	if rv.err != "" || len(rv.entries) < 2 || rv.entries[0].Name != "sub" || !rv.entries[0].Dir {
		t.Fatalf("%q %+v", rv.err, rv.entries)
	}
	for _, e := range rv.entries {
		if e.Name == ".git" {
			t.Fatal("Git's own folder listed")
		}
	}

	// Edit and save.
	s.remoteOpen(rv, "a.txt", 0)
	d := rv.doc
	if d == nil || d.err != "" || d.buf.String() != "one\ntwo\n" || rv.pane != paneFile {
		t.Fatalf("%+v", d)
	}
	d.buf.Set("one\nTWO\n")
	if s.files.remote.unsaved() != 1 {
		t.Fatal("quitting would drop the change unasked")
	}
	s.remoteSave(rv, d, false)
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\nTWO\n" || d.buf.Modified() || d.err != "" {
		t.Fatalf("saved %q, err %q", b, d.err)
	}

	// Changed there meanwhile: nothing is written until the user says so.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.buf.Set("mine\n")
	s.remoteSave(rv, d, false)
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); !d.conflict || string(b) != "theirs\n" {
		t.Fatalf("conflict %v, file %q", d.conflict, b)
	}
	s.remoteReload(rv, d)
	if d.conflict || d.buf.String() != "theirs\n" || d.buf.Modified() {
		t.Fatal("reload", d.buf.String())
	}
	d.buf.Set("mine\n")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("theirs again\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.remoteSave(rv, d, false)
	s.remoteSave(rv, d, true)
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); d.conflict || string(b) != "mine\n" {
		t.Fatalf("overwrite: %q", b)
	}

	// Who last changed each line, and what a commit changed.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.remoteReload(rv, d)
	s.remoteBlame(rv, d)
	if d.blameErr != "" || d.blame == nil || len(d.blame.Lines) != 2 || d.blame.Commits[0].Author != "Tester" {
		t.Fatalf("%q %+v", d.blameErr, d.blame)
	}
	s.remoteShowHistory(rv)
	if rv.histErr != "" || len(rv.history) != 1 || rv.history[0].Subject != "第一次" {
		t.Fatalf("%q %+v", rv.histErr, rv.history)
	}
	s.remoteShowCommit(rv, rv.history[0].ID)
	if rv.commit == nil || len(rv.commit.Files) != 2 || rv.pane != paneCommit {
		t.Fatalf("%q %+v", rv.histErr, rv.commit)
	}

	// Search the text there.
	rv.query = "needle"
	s.remoteSearch(rv)
	if rv.searchErr != "" || rv.found == nil || rv.found.Total != 1 || rv.found.Files[0].RelPath != "sub/b.txt" {
		t.Fatalf("%q %+v", rv.searchErr, rv.found)
	}

	// Out of the workspace: refused there.
	rv.doc = nil
	s.remoteOpen(rv, "../outside.txt", 0)
	if rv.doc.err == "" {
		t.Fatal("opened a path out of the workspace")
	}
	rv.doc = nil

	// New, rename, delete and undo.
	rv.pane = paneTree
	s.remoteNamed(rv, &remoteName{dir: "sub", text: "c.txt"})
	if _, err := os.Stat(filepath.Join(dir, "sub", "c.txt")); err != nil || rv.doc == nil || rv.doc.path != "sub/c.txt" {
		t.Fatal("new file", err)
	}
	s.remoteNamed(rv, &remoteName{dir: "sub", path: "sub/c.txt", text: "d.txt"})
	if _, err := os.Stat(filepath.Join(dir, "sub", "d.txt")); err != nil || rv.doc.path != "sub/d.txt" {
		t.Fatal("rename", err)
	}
	rv.doc = nil
	s.remoteAskTrash(rv, "sub/d.txt", mesh.TreeEntry{Name: "d.txt"})
	if s.files.confirm == nil {
		t.Fatal("deleted without asking")
	}
	s.files.confirm.run()
	s.files.confirm = nil
	if _, err := os.Stat(filepath.Join(dir, "sub", "d.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not deleted")
	}
	if rv.undo == nil {
		t.Fatal("no undo")
	}
	s.remoteUndo(rv)
	if _, err := os.Stat(filepath.Join(dir, "sub", "d.txt")); err != nil {
		t.Fatal("undo", err)
	}
	_ = wait
}

func TestRemoteFilesQuickOpenAndLinks(t *testing.T) {
	s, _, ws, dir, wait := remoteFilesSetup(t)
	s.mu.Lock()
	v := s.views[ws]
	s.openRemoteQuick(v)
	s.mu.Unlock()
	wait(func() bool { q := &s.files.quick; return q.listed && !q.running })
	s.mu.Lock()
	q := &s.files.quick
	if q.err != "" || !q.remote || !strings.Contains(strings.Join(q.files, ","), "sub/b.txt") {
		t.Fatalf("%q %v", q.err, q.files)
	}
	q.query = "b.txt"
	s.matchQuick()
	s.mu.Unlock()
	wait(func() bool { return !s.files.quick.running })
	s.mu.Lock()
	if len(q.items) == 0 || filepath.ToSlash(q.items[0].path) != "sub/b.txt" {
		t.Fatalf("%+v", q.items)
	}
	q.query = "@main"
	s.matchQuick()
	if q.err == "" {
		t.Fatal("symbols looked up in this computer's files")
	}
	q.open = false
	s.stopQuick()
	s.mu.Unlock()

	// A link in a conversation names the file by its path there.
	if !s.openRemoteLink(ws, filepath.Join(dir, "sub", "b.txt"), 1) {
		t.Fatal("link not taken")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rv := s.remoteViewOf(v, nil)
	if rv.doc == nil || rv.doc.path != "sub/b.txt" || rv.doc.err != "" {
		t.Fatalf("%+v, notice %q", rv.doc, s.notice)
	}
}

func TestRemoteFilesReadOnlyAndOld(t *testing.T) {
	s, host, ws, dir, _ := remoteFilesSetup(t)
	if err := host.SetPeerRole("desktop-A", mesh.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.views[ws]
	rv := s.remoteViewOf(v, nil)
	// The device that gave read-only access refuses changes whatever the
	// window believes.
	rv.doc = &remoteDoc{path: "a.txt"}
	s.remoteOpen(rv, "a.txt", 0)
	rv.doc = nil
	s.remoteOpen(rv, "a.txt", 0)
	if rv.doc.err != "" {
		t.Fatal("read-only cannot read:", rv.doc.err)
	}
	rv.doc.buf.Set("x")
	s.remoteSave(rv, rv.doc, true)
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" || rv.doc.err == "" {
		t.Fatalf("read-only device saved: %q", b)
	}
	s.remote.activeRole = mesh.RoleReadOnly
	if s.remoteReadOnly(nil) == "" {
		t.Fatal("read-only role can edit")
	}
	s.remote.activeSnap.Trees = false
	if why := s.remoteFilesWhy(v); !strings.Contains(why, "版本较旧") {
		t.Fatal(why)
	}
	if msg := remoteErr(&jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown remote method"}); !strings.Contains(msg, "版本较旧") {
		t.Fatal(msg)
	}
}

func TestRemoteRel(t *testing.T) {
	for _, c := range []struct {
		dir, p, want string
		ok           bool
	}{
		{"/w", "/w/a/b.go", "a/b.go", true},
		{`C:\w`, `C:\w\a\b.go`, "a/b.go", true},
		{"/w/", "/w/a", "a", true},
		{"/w", "/wx/a", "", false},
		{"/w", "/w/../x", "", false},
		{"/w", "/w", "", false},
		{"", "/a", "", false},
	} {
		got, ok := remoteRel(c.dir, c.p)
		if got != c.want || ok != c.ok {
			t.Errorf("remoteRel(%q, %q) = %q, %v", c.dir, c.p, got, ok)
		}
	}
}

func TestRemoteFilesColumnDraws(t *testing.T) {
	s, _, ws, _, _ := remoteFilesSetup(t)
	s.mu.Lock()
	v := s.views[ws]
	rv := s.remoteViewOf(v, nil)
	s.mu.Unlock()
	tt := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.remoteFilesColumn(c, useTheme(c, app.Appearance{}), v, nil)
	}, 420, 700)
	frame := func(want string) {
		t.Helper()
		for range 50 {
			tt.Frame()
			if tt.HasText(want) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %q in %q", want, tt.Texts())
	}
	frame("sub")
	frame("a.txt")
	s.mu.Lock()
	s.remoteOpen(rv, "a.txt", 0)
	s.mu.Unlock()
	frame("a.txt")
	s.mu.Lock()
	s.remoteBlame(rv, rv.doc)
	s.mu.Unlock()
	frame("Tester")
	s.mu.Lock()
	s.remoteShowHistory(rv)
	s.mu.Unlock()
	frame("第一次")
	s.mu.Lock()
	s.remoteShowCommit(rv, rv.history[0].ID)
	s.mu.Unlock()
	frame("sub/b.txt")
	s.mu.Lock()
	rv.pane, rv.query = paneSearch, "needle"
	s.remoteSearch(rv)
	s.mu.Unlock()
	frame("sub/b.txt")
	s.mu.Lock()
	s.remote.activeRole = mesh.RoleReadOnly
	rv.pane = paneFile
	rv.doc.blameOn = false
	s.mu.Unlock()
	frame(tx("只读：那台设备只允许这里查看"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if !rv.doc.st.ReadOnly {
		t.Fatal("read-only device can type in the file")
	}
}
