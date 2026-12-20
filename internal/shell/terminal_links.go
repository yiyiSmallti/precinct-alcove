package shell

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui/editor"
)

func terminalPosition(link string) (path string, line, col int) {
	path = stripLine(link)
	if path == link {
		return
	}
	numbers := strings.Split(link[len(path)+1:], ":")
	line, _ = strconv.Atoi(numbers[0])
	if len(numbers) == 2 {
		col, _ = strconv.Atoi(numbers[1])
	}
	return
}

func (s *Shell) terminalLink(v *wsView, tk *taskView, term *vterm.Terminal, link string) bool {
	if strings.HasPrefix(link, "file://") {
		u, err := url.Parse(link)
		if err != nil || u.Host != "" && u.Host != "localhost" {
			return true
		}
		link = u.Path
		if runtime.GOOS == "windows" {
			link = strings.TrimPrefix(link, "/")
		}
	} else if isWebPage(link) && s.linkRoutes() {
		s.post(func() { s.followLink(v, link) })
		return true
	} else if strings.Contains(link, "://") || strings.HasPrefix(link, "mailto:") {
		return false
	}
	var cwd string
	var printed []printedPath
	if term != nil {
		cwd = term.Dir()
		if terminalLinkOS == "windows" {
			printed = printedPaths(term, link)
		}
	}
	s.post(func() {
		if s.views[v.ws.ID] != v {
			return
		}
		if s.elsewhere() {
			s.notice = tx("另一台设备上的文件不能在这里打开")
			return
		}
		if !filepath.IsAbs(cwd) {
			cwd = terminalDir(v, tk)
		}
		if len(printed) == 0 {
			s.openTerminalFile(v, cwd, link)
			return
		}
		go func() { // it asks the disk which files there are
			files := windowsFiles(printed, cwd, func(p string) bool { _, err := os.Stat(p); return err == nil })
			s.post(func() {
				if len(files) > 1 && tk != nil {
					tk.termTools.files = files
				} else if len(files) > 0 {
					s.openTerminalFile(v, cwd, files[0])
				}
			})
		}()
	})
	return true
}

// openTerminalFile opens the file a terminal in cwd printed as link, at the
// line it says (UI thread).
func (s *Shell) openTerminalFile(v *wsView, cwd, link string) {
	ws := v.ws.ID
	if s.views[ws] != v {
		return
	}
	path, line, col := terminalPosition(link)
	full := filepath.Clean(absIn(cwd, path))
	if line <= 0 {
		s.openPath(ws, full)
		return
	}
	st, id := s.sideOf(v), fileTabID(full)
	column := func() {
		if fp := st.preview(id); fp != nil && col > 0 {
			fp.col = col
			if fp.edit != nil && fp.edit.st != nil {
				gotoTerminalLine(fp.edit.st, line, col)
			}
		}
	}
	if st.find(id) != nil {
		s.showAt(v, full, line)
		column()
		return
	}
	go func() {
		s.openFileNow(ws, full, nil, line)
		s.post(column)
	}()
}

// gotoTerminalLine puts the caret at line and col, from 1 and in characters.
func gotoTerminalLine(st *editor.State, line, col int) {
	row := min(max(line-1, 0), st.Buffer.LineCount()-1)
	text := st.Buffer.Line(row)
	offset := 0
	for i := 1; i < col && offset < len(text); i++ {
		_, n := utf8.DecodeRuneInString(text[offset:])
		offset += n
	}
	st.GoTo(editor.Pos{Line: row, Col: offset})
}
