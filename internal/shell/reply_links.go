package shell

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// replyLink follows the links of a reply given in dir, a folder of v's: a web
// page as web does, or in the system's browser without it, and a file in the
// column beside the task, at the line the link names.
func (s *Shell) replyLink(web func(string), v *wsView, dir string) func(string) {
	return func(raw string) {
		if path, line, ok := linkedFile(raw); ok {
			s.openLinkedFile(v, absIn(dir, path), line)
			return
		}
		switch {
		case web != nil:
			web(raw)
		case ui.SafeToOpen(raw):
			go func() { _ = mygo.Shell.OpenExternal(raw) }()
		}
	}
}

// previewMarkdown is how 看板's preview draws tk's replies: as the palette
// does, their links followed as on the task's page.
func (s *Shell) previewMarkdown(pal *palette, v *wsView, tk *taskView) *markdown.Options {
	dir := taskDir(v, tk)
	if tk.previewMD == nil || tk.previewBase != pal.md || tk.previewDir != dir {
		tk.previewMD = &markdown.Options{Theme: pal.md.Theme, Extensions: pal.md.Extensions, Code: pal.md.Code,
			CodeBlock: pal.md.CodeBlock, WrapCode: pal.md.WrapCode, OnLink: s.replyLink(pal.md.OnLink, v, dir)}
		tk.previewBase, tk.previewDir = pal.md, dir
	}
	tk.previewMD.Block = pal.md.Block
	return tk.previewMD
}

// openLinkedFile opens the file a reply links to. A model wrote the link, so
// only a file shows: a folder, which may be a program, does not open.
func (s *Shell) openLinkedFile(v *wsView, path string, line int) {
	if s.elsewhere() {
		s.openPathAt(v.ws.ID, path, line)
		return
	}
	go func() { // it asks the disk
		info, err := os.Stat(path)
		s.post(func() {
			switch {
			case err != nil:
				s.notice = tx("无法打开文件：") + describe(err)
			case !info.Mode().IsRegular():
				s.notice = tx("链接指向的不是文件：") + path
			default:
				s.openPathAt(v.ws.ID, path, line)
			}
		})
	}()
}

var lineAnchor = regexp.MustCompile(`^L?(\d+)(?:[-:,CL].*)?$`)

// linkedFile is the file a link in a reply names, and its line from 1, 0 for
// none: notes/a.md, /tmp/a.go:12, a.go#L12 or file:///tmp/a.go. It is not ok
// for a web address, another scheme or a heading.
func linkedFile(raw string) (path string, line int, ok bool) {
	if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "//") || strings.ContainsRune(raw, 0) {
		return "", 0, false
	}
	path, anchor, _ := strings.Cut(raw, "#")
	if rest, file := strings.CutPrefix(path, "file://"); file {
		rest = strings.TrimPrefix(rest, "localhost")
		if !strings.HasPrefix(rest, "/") {
			return "", 0, false // another computer's
		}
		if path = rest; runtime.GOOS == "windows" {
			path = strings.TrimPrefix(path, "/")
		}
	}
	if p, err := url.PathUnescape(path); err == nil {
		path = p
	}
	path, line, _ = terminalPosition(path)
	if i := strings.IndexAny(path, `:/\`); i >= 0 && path[i] == ':' && !filepath.IsAbs(path) {
		return "", 0, false // a scheme
	}
	if m := lineAnchor.FindStringSubmatch(anchor); m != nil && line == 0 {
		line, _ = strconv.Atoi(m[1])
	}
	return path, line, path != ""
}
