package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary is its own language server when fakeServer is set: it
// appends what it is sent to the file of that name.
const fakeServer = "LSP_TEST_LOG"

func TestMain(m *testing.M) {
	if log := os.Getenv(fakeServer); log != "" {
		serve(log)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func serve(logFile string) {
	log, _ := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	mode := os.Getenv("LSP_TEST_MODE")
	fmt.Fprintln(log, "start")
	if mode == "broken" {
		fmt.Fprintln(os.Stderr, "no such component")
		os.Exit(1)
	}
	in := bufio.NewReader(os.Stdin)
	// Headers in another order, and a body over several lines.
	write := func(v any) {
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Printf("Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s", len(b), b)
	}
	fmt.Print("a wrapper says hello\n\n")
	docs := map[string]string{}
	for {
		size := 0
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if line = strings.TrimSpace(line); line == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Content-Length: "); ok {
				size, _ = strconv.Atoi(v)
			}
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(in, body); err != nil {
			return
		}
		var msg struct {
			ID     *int
			Method string
			Params struct {
				TextDocument struct {
					URI, Text string
					Version   int
				}
				ContentChanges []struct{ Text string }
				Position       Position
				Changes        []fileEvent
			}
		}
		_ = json.Unmarshal(body, &msg)
		doc := msg.Params.TextDocument
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"capabilities": map[string]any{
				"definitionProvider": true, "referencesProvider": map[string]any{}, "documentSymbolProvider": true, "hoverProvider": mode != "plain",
			}}
		case "initialized":
			write(map[string]any{"jsonrpc": "2.0", "id": "cfg", "method": "workspace/configuration", "params": map[string]any{"items": []any{map[string]any{"section": "x"}}}})
		case "textDocument/didOpen":
			docs[doc.URI] = doc.Text
		case "textDocument/didChange":
			docs[doc.URI] = msg.Params.ContentChanges[0].Text
		case "textDocument/didClose":
			delete(docs, doc.URI)
		case "textDocument/definition":
			if mode == "crash" {
				fmt.Fprintln(os.Stderr, "panic: out of ideas")
				os.Exit(2)
			}
			// The first line of the text it knows that has "def" in it, and
			// the file beside it.
			line := 0
			for i, l := range strings.Split(docs[doc.URI], "\n") {
				if strings.Contains(l, "def") {
					line = i
					break
				}
			}
			other := doc.URI[:strings.LastIndexByte(doc.URI, '/')+1] + "other%20file.go"
			result = []any{
				map[string]any{"uri": doc.URI, "range": Range{Position{line, 3}, Position{line, 4}}},
				map[string]any{"targetUri": other, "targetSelectionRange": Range{Position{1, 4}, Position{1, 5}}},
				map[string]any{"uri": "jdt://contents/rt.jar", "range": Range{}},
			}
		case "textDocument/hover":
			result = map[string]any{"contents": []any{map[string]any{"language": "go", "value": "func f()"}, "It is **f**."}}
		}
		fmt.Fprintln(log, msg.Method, msg.Params.Position, doc.Version, strings.ReplaceAll(docs[doc.URI], "\n", "|"), len(msg.Params.Changes))
		switch {
		case msg.Method == "exit":
			return
		case msg.ID != nil && msg.Method != "":
			write(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		}
	}
}

type world struct {
	t    *testing.T
	log  string
	root string
	m    *Manager
	docs []Doc
}

func newWorld(t *testing.T, mode string, idle time.Duration) *world {
	t.Helper()
	w := &world{t: t, log: filepath.Join(t.TempDir(), "log"), root: t.TempDir()}
	w.m = NewManager(Config{Env: append(os.Environ(), fakeServer+"="+w.log, "LSP_TEST_MODE="+mode), Idle: idle})
	t.Cleanup(w.m.Close)
	return w
}

func (w *world) query(name, text string, version uint64, offset int) Query {
	w.t.Helper()
	bin, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	file := filepath.Join(w.root, name)
	docs := append([]Doc{{Path: file, ID: name, Version: version, Text: func() string { return text }}}, w.docs...)
	return Query{Target: Target{Server: servers[0], Name: "fake", Bin: bin, Root: w.root}, Docs: docs, File: file, Offset: offset}
}

func (w *world) lines(prefix string) []string {
	b, _ := os.ReadFile(w.log)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// The server answers about the text in the editor, not the disk's, and the
// places it names come back in bytes.
func TestDefinitionOfUnsavedText(t *testing.T) {
	w := newWorld(t, "", 0)
	if err := os.WriteFile(filepath.Join(w.root, "other file.go"), []byte("x\n😀中defs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := "a\n😀中def 名字\n"
	q := w.query("a.go", text, 1, strings.Index(text, "名字"))
	got, err := w.m.Definition(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	want := []Location{
		{File: q.File, Line: 2, Col: len("😀中") + 1, Preview: "😀中def 名字"},
		{File: filepath.Join(w.root, "other file.go"), Line: 2, Col: len("😀中d") + 1, Preview: "😀中defs"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// The emoji is two units, the other characters one each.
	if l := w.lines("textDocument/definition"); len(l) != 1 || !strings.Contains(l[0], "{1 7}") {
		t.Fatalf("asked at %v", l)
	}

	// Asked again after an edit, it has the new text; the file closed
	// meanwhile is closed there too.
	w.docs = []Doc{{Path: filepath.Join(w.root, "b.go"), ID: "b", Version: 1, Text: func() string { return "bee" }}}
	if _, err = w.m.Definition(t.Context(), w.query("a.go", "\n\n\ndef", 2, 0)); err != nil {
		t.Fatal(err)
	}
	w.docs = nil
	if got, err = w.m.Definition(t.Context(), w.query("a.go", "\n\n\ndef", 2, 0)); err != nil || got[0].Line != 4 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if l := w.lines("textDocument/didChange"); len(l) != 1 || !strings.Contains(l[0], " 2 |||def") {
		t.Fatalf("changes %v", l)
	}
	if o, c := w.lines("textDocument/didOpen"), w.lines("textDocument/didClose"); len(o) != 2 || len(c) != 1 || len(w.lines("start")) != 1 {
		t.Fatalf("opened %v, closed %v", o, c)
	}
}

// Files other programs change on the disk are told to the server.
func TestChangedFilesAreTold(t *testing.T) {
	w := newWorld(t, "", 0)
	q := w.query("a.go", "def", 1, 0)
	if _, err := w.m.Definition(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new.go", "notes.txt", "go.mod"} {
		if err := os.WriteFile(filepath.Join(w.root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := w.m.sessions[q.Target.key()]
	s.scanned = time.Time{}
	if _, err := w.m.Definition(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if l := w.lines("workspace/didChangeWatchedFiles"); len(l) != 1 || !strings.HasSuffix(l[0], " 2") {
		t.Fatalf("told %v", l)
	}
}

func TestHoverForms(t *testing.T) {
	w := newWorld(t, "", 0)
	h, err := w.m.Hover(t.Context(), w.query("a.go", "go name()", 1, 4))
	if err != nil {
		t.Fatal(err)
	}
	if h.Markdown != "```go\nfunc f()\n```\n\nIt is **f**." || h.Start != 3 || h.End != 7 {
		t.Fatalf("got %+v", h)
	}
	for raw, want := range map[string]string{
		`null`:                                "",
		`{"kind":"markdown","value":" *x* "}`: "*x*",
		`{"kind":"plaintext","value":"a*b*"}`: "```\na*b*\n```",
		`["",{"language":"c","value":"int"}]`: "```c\nint\n```",
	} {
		if got := hoverText(json.RawMessage(raw)); got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
	w = newWorld(t, "plain", 0)
	if _, err := w.m.Hover(t.Context(), w.query("a.go", "x", 1, 0)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

// A server that keeps crashing is started a few times, then no more until
// the user asks for it.
func TestCrashesAreLimited(t *testing.T) {
	for _, mode := range []string{"crash", "broken"} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t, mode, 0)
			q := w.query("a.go", "def", 1, 0)
			for i := range maxCrashes {
				if _, err := w.m.Definition(t.Context(), q); err == nil || errors.Is(err, ErrStopped) {
					t.Fatalf("try %d: %v", i, err)
				}
				eventually(t, "the server is gone", func() bool { return len(w.m.Running()) == 0 })
			}
			_, err := w.m.Definition(t.Context(), q)
			if !errors.Is(err, ErrStopped) || len(w.lines("start")) != maxCrashes {
				t.Fatalf("got %v after %d starts", err, len(w.lines("start")))
			}
			why := map[string]string{"crash": "panic: out of ideas", "broken": "no such component"}[mode]
			if st, got := w.m.State(q.Target); st != Stopped || got != why {
				t.Fatalf("state %v, %q", st, got)
			}
			w.m.Restart(q.Target)
			if _, err := w.m.Definition(t.Context(), q); errors.Is(err, ErrStopped) || len(w.lines("start")) != maxCrashes+1 {
				t.Fatalf("after a restart: %v", err)
			}
		})
	}
}

func TestIdleServerStops(t *testing.T) {
	w := newWorld(t, "", 150*time.Millisecond)
	q := w.query("a.go", "def", 1, 0)
	if _, err := w.m.Definition(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it was asked to exit", func() bool { return len(w.lines("exit")) == 1 })
	if st, why := w.m.State(q.Target); st != Off || why != "" {
		t.Fatalf("state %v, %q", st, why)
	}
	if _, err := w.m.Definition(t.Context(), q); err != nil || len(w.lines("start")) != 2 {
		t.Fatalf("did not start again: %v", err)
	}
}

func TestStopUnderAndClose(t *testing.T) {
	w := newWorld(t, "", 0)
	q := w.query("a.go", "def", 1, 0)
	if _, err := w.m.Definition(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	s := w.m.sessions[q.Target.key()]
	w.m.StopUnder(filepath.Join(w.root, "elsewhere"))
	if len(w.m.Running()) != 1 {
		t.Fatal("stopped a server of another folder")
	}
	w.m.StopUnder(filepath.Dir(w.root))
	select {
	case <-s.gone:
	default:
		t.Fatal("still running")
	}
	if _, err := w.m.Definition(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	w.m.Close()
	if _, err := w.m.Definition(t.Context(), q); !errors.Is(err, errClosed) || len(w.m.Running()) != 0 {
		t.Fatalf("after Close: %v", err)
	}
}

func TestServersAreFew(t *testing.T) {
	w := newWorld(t, "", 0)
	first := w.root
	for range maxServers + 1 {
		if _, err := w.m.Definition(t.Context(), w.query("a.go", "def", 1, 0)); err != nil {
			t.Fatal(err)
		}
		w.root = t.TempDir()
	}
	if r := w.m.Running(); len(r) != maxServers || slices.Contains(r, filepath.Clean(first)) {
		t.Fatalf("running %v", r)
	}
}

// Giving up on a question does not break the server for the next one.
func TestCanceledQuestion(t *testing.T) {
	w := newWorld(t, "", 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := w.query("a.go", "def", 1, 0)
	if _, err := w.m.Definition(ctx, q); err == nil {
		t.Fatal("answered")
	}
	if _, err := w.m.Definition(t.Context(), q); err != nil || len(w.lines("start")) != 1 {
		t.Fatalf("%v, %d starts", err, len(w.lines("start")))
	}
}

func TestPositions(t *testing.T) {
	text := "ab\n中😀x\r\nend"
	for _, at := range []int{0, 2, 3, 6, 10, 11, 13, len(text)} {
		if back := offsetOf(text, positionAt(text, at)); back != at {
			t.Errorf("offset %d came back as %d", at, back)
		}
	}
	if p := positionAt(text, 10); p != (Position{1, 3}) {
		t.Errorf("after the emoji: %v", p)
	}
	for p, want := range map[Position]int{{1, 2}: 6, {1, 99}: 11, {9, 0}: len(text), {0, 99}: 2} {
		if got := offsetOf(text, p); got != want {
			t.Errorf("%v: got %d, want %d", p, got, want)
		}
	}
}

func TestFileAddresses(t *testing.T) {
	for _, c := range []struct {
		path, uri string
		windows   bool
	}{
		{"/a b/中#?.go", "file:///a%20b/%E4%B8%AD%23%3F.go", false},
		{`C:\a b\c.go`, "file:///C:/a%20b/c.go", true},
		{`\\host\share\c.go`, "file://host/share/c.go", true},
	} {
		if got := pathURIOn(c.path, c.windows); got != c.uri {
			t.Errorf("%s: got %s", c.path, got)
		}
		if got := uriPathOn(c.uri, c.windows); got != c.path {
			t.Errorf("%s: got %s", c.uri, got)
		}
	}
	if got := uriPathOn("file:///c%3A/x/y.go", true); got != `C:\x\y.go` {
		t.Errorf("got %s", got)
	}
	if uriPathOn("untitled:x", false) != "" {
		t.Error("an address of no file has a path")
	}
}

func TestFindServer(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")
	t.Setenv("PATH", "")
	file := filepath.Join(root, "sub", "deep", "x.rs")
	for _, f := range []string{file, filepath.Join(root, "sub", "Cargo.toml"), filepath.Join(root, "sub", "deep", "Cargo.toml")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := Find(root, file)
	if got.Server == nil || got.Bin != "" || got.Root != filepath.Join(root, "sub") || got.Server.Install() == "" {
		t.Fatalf("got %+v", got)
	}
	if Find(root, filepath.Join(root, "notes.md")).Server != nil {
		t.Fatal("a server for Markdown")
	}
	bin := filepath.Join(home, "go", "bin", "gopls")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := Find(root, filepath.Join(root, "a.go")); got.Bin != bin || got.Root != root {
		t.Fatalf("got %+v", got)
	}
}

// With a real server, when this computer has clangd.
func TestClangd(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.cpp")
	header := filepath.Join(root, "lib.h")
	if err := os.WriteFile(header, []byte("// 说明\n/// Adds 😀 up.\nint add(int a, int b);\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	target := Find(root, file)
	if target.Bin == "" || exec.Command(target.Bin, "--version").Run() != nil {
		t.Skip("no clangd here")
	}
	m := NewManager(Config{Env: os.Environ()})
	defer m.Close()
	text := "#include \"lib.h\"\nstruct Box { int size; };\nint main() { /* 😀 */ return add(1, 2); }\n"
	q := Query{Target: target, File: file, Offset: strings.Index(text, "add("),
		Docs: []Doc{{Path: file, ID: 1, Version: 1, Text: func() string { return text }}}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	at, err := m.Definition(ctx, q)
	if err != nil || len(at) != 1 || at[0].File != header || at[0].Line != 3 || at[0].Col != 5 {
		t.Fatalf("definition: %+v, %v", at, err)
	}
	if at, _, err = m.References(ctx, q); err != nil || !slices.ContainsFunc(at, func(l Location) bool { return l.File == file && l.Line == 3 }) {
		t.Fatalf("references: %+v, %v", at, err)
	}
	if h, err := m.Hover(ctx, q); err != nil || !strings.Contains(h.Markdown, "Adds") || text[h.Start:h.End] != "add" {
		t.Fatalf("hover: %+v, %v", h, err)
	}
	syms, err := m.Symbols(ctx, q)
	if err != nil || len(syms) != 3 || syms[0].Name != "Box" || syms[1].Name != "size" || syms[1].Level != 2 || syms[2].Line != 3 {
		t.Fatalf("symbols: %+v, %v", syms, err)
	}
}
