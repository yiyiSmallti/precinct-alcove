package shell

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// fakeGoplsLog makes this binary, under the name gopls, a language server
// that notes what it is asked in the file of that name.
const fakeGoplsLog = "FAKE_GOPLS_LOG"

func init() {
	if log := os.Getenv(fakeGoplsLog); log != "" && strings.HasPrefix(filepath.Base(os.Args[0]), "gopls") {
		fakeGopls(log)
		os.Exit(0)
	}
}

func fakeGopls(logFile string) {
	log, _ := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	in := bufio.NewReader(os.Stdin)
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
				TextDocument   struct{ URI, Text string }
				ContentChanges []struct{ Text string }
			}
		}
		_ = json.Unmarshal(body, &msg)
		fmt.Fprintln(log, msg.Method)
		uri := msg.Params.TextDocument.URI
		dir := uri[:strings.LastIndexByte(uri, '/')+1]
		place := func(uri string, line int) map[string]any {
			at := map[string]int{"line": line, "character": 5}
			return map[string]any{"uri": uri, "range": map[string]any{"start": at, "end": at}}
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"capabilities": map[string]any{
				"definitionProvider": true, "referencesProvider": true, "hoverProvider": true, "documentSymbolProvider": true,
			}}
		case "textDocument/didOpen":
			docs[uri] = msg.Params.TextDocument.Text
		case "textDocument/didChange":
			docs[uri] = msg.Params.ContentChanges[0].Text
		case "textDocument/definition":
			result = place(dir+"right.go", 2)
		case "textDocument/references":
			result = []any{place(uri, 2), place(dir+"right.go", 2)}
		case "textDocument/hover":
			result = map[string]any{"contents": map[string]any{"kind": "markdown", "value": "服务给的说明"}}
		case "textDocument/documentSymbol":
			_, name, _ := strings.Cut(docs[uri], "// ")
			name, _, _ = strings.Cut(name, "\n")
			result = []any{map[string]any{"name": "来自服务:" + name, "kind": 12, "selectionRange": place(uri, 0)["range"]}}
		case "exit":
			return
		}
		if msg.ID != nil {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
			fmt.Printf("Content-Length: %d\r\n\r\n%s", len(b), b)
		}
	}
}

// onlyGopls leaves this computer with the fake gopls for a language server,
// or none, and returns what it was asked so far.
func onlyGopls(t *testing.T, installed bool) (asked func() []string) {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home, "GOBIN": "", "GOPATH": "", "PATH": ""} {
		t.Setenv(k, v)
	}
	log := filepath.Join(home, "log")
	t.Setenv(fakeGoplsLog, log)
	if installed {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(home, "go", "bin", "gopls")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
			t.Fatal(err)
		}
		if os.Symlink(self, bin) != nil && os.Link(self, bin) != nil {
			t.Skip("cannot give the test binary another name")
		}
	}
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Fields(string(b))
	}
}

var navFiles = map[string]string{
	"main.go":  "package x\n// 盘上的\nvar a = Thing\n",
	"named.go": "package x\n\nvar Thing = 1\n",
	"right.go": "package x\n\nvar right = 1\n",
}

// navTo puts the caret of fp at offset.
func navTo(t *testing.T, s *Shell, fp *filePreviewState, offset int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	fp.edit.st.Select(offset, offset)
}

// TestLanguageServerNeedsTrust: a search goes by name, starting nothing,
// until the user trusts the project; then the server's answer counts, and
// the choice is kept.
func TestLanguageServerNeedsTrust(t *testing.T) {
	asked := onlyGopls(t, true)
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, navFiles)
	fp := editFile(t, s, tt, v, dir, "main.go")
	at := strings.Index(navFiles["main.go"], "Thing") + 2
	navTo(t, s, fp, at)
	tt.Frame()
	if !tt.HasText("按名字查找") {
		t.Fatalf("the bar does not say how names are found; texts: %v", tt.Texts())
	}
	click(t, tt, "定义")
	until(t, tt, s, func() bool { return s.previewOf(v).path == filepath.Join(dir, "named.go") })
	if got := asked(); len(got) != 0 {
		t.Fatalf("started without trust: %v", got)
	}

	s.mu.Lock()
	s.switchToFile(v, fp.path)
	s.mu.Unlock()
	tt.Frame()
	click(t, tt, "信任并启动")
	until(t, tt, s, func() bool { return s.previewOf(v).path == filepath.Join(dir, "right.go") })
	until(t, tt, s, func() bool {
		e := s.previewOf(v).edit
		return e != nil && e.st.CursorPos() == editor.Pos{Line: 2, Col: 5}
	})
	if tt.HasText("信任并启动") || !tt.HasText("gopls") {
		t.Fatalf("texts: %v", tt.Texts())
	}
	if s.App.CodeTrustOf(dir, dir, "") != app.CodeTrustAllowed {
		t.Fatal("the choice was not kept")
	}

	s.CloseEdits()
	if got := asked(); got[len(got)-1] != "exit" {
		t.Fatalf("quitting did not end it: %v", got)
	}
}

// TestLanguageServerAnswers: the hover and the outline are the server's, and
// of the text as it is in the editor.
func TestLanguageServerAnswers(t *testing.T) {
	onlyGopls(t, true)
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, navFiles)
	if err := s.App.SetCodeTrust(dir, app.CodeTrustAllowed); err != nil {
		t.Fatal(err)
	}
	fp := editFile(t, s, tt, v, dir, "main.go")
	text := "package x\n// 没保存的\nvar a = Thing\n"
	put(s, fp, text)
	click(t, tt, "大纲")
	until(t, tt, s, func() bool { return tt.HasText("来自服务:没保存的") })

	navTo(t, s, fp, strings.Index(text, "Thing")+2)
	s.mu.Lock()
	fp.edit.st.Run(editor.ShowHover)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return tt.HasText("服务给的说明") })

	click(t, tt, "引用")
	until(t, tt, s, func() bool { return tt.HasText("引用：Thing（2）") && tt.HasText("right.go:3") })
	if tt.HasText("下面是按名字找到的") {
		t.Fatal("the server's answer is said to be by name")
	}
}

// TestLanguageServerRefused: 不用 is kept, and the setting off asks nothing.
func TestLanguageServerRefused(t *testing.T) {
	asked := onlyGopls(t, true)
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, navFiles)
	fp := editFile(t, s, tt, v, dir, "main.go")
	navTo(t, s, fp, strings.Index(navFiles["main.go"], "Thing")+2)
	click(t, tt, "引用")
	click(t, tt, "不用")
	click(t, tt, "引用")
	until(t, tt, s, func() bool { return tt.HasText("引用：Thing（2）") })
	if tt.HasText("信任并启动") {
		t.Fatal("asked again")
	}

	if err := s.App.SetCodeTrust(dir, app.CodeTrustAllowed); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.setLanguageServers(false)
	s.mu.Unlock()
	click(t, tt, "引用")
	until(t, tt, s, func() bool { return !fp.edit.nav.busy })
	if got := asked(); len(got) != 0 || tt.HasText("按名字查找") {
		t.Fatalf("used while off: %v", got)
	}
	until(t, tt, s, func() bool { st, err := s.App.Settings(); return err == nil && st.Editor.NoLanguageServers })
}

// TestLanguageServerMissing: without one, the search goes by name and says
// how to install it.
func TestLanguageServerMissing(t *testing.T) {
	onlyGopls(t, false)
	s, tt := editorShell(t, app.EditorSettings{})
	var copied string
	s.CopyText = func(text string) { copied = text }
	v, dir := editWS(t, s, tt, navFiles)
	fp := editFile(t, s, tt, v, dir, "main.go")
	navTo(t, s, fp, strings.Index(navFiles["main.go"], "Thing")+2)
	click(t, tt, "引用")
	const install = "go install golang.org/x/tools/gopls@latest"
	if !tt.HasText("没有装 gopls") || !tt.HasText(install) || tt.HasText("信任并启动") {
		t.Fatalf("texts: %v", tt.Texts())
	}
	click(t, tt, "复制命令")
	if copied != install {
		t.Fatalf("copied %q", copied)
	}
	tt.Advance(time.Second)
	click(t, tt, "按名字查找")
	if m := tt.Texts(); !slices.Contains(m, "复制安装命令") {
		t.Fatalf("menu %v %v", m, tt.Menu())
	}
}
