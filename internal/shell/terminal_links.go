package shell

import (
	"bytes"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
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
	if fp := s.sideOf(v).previews[fileTabID(full)]; fp != nil && fp.edit != nil {
		s.switchToFile(v, full)
		if line > 0 {
			gotoTerminalLine(fp.edit.st, line, col)
		}
		return
	}
	go s.openTerminalSource(v, ws, full, line, col)
}

func (s *Shell) openTerminalSource(v *wsView, ws, full string, line, col int) {
	if line <= 0 {
		s.openPath(ws, full)
		return
	}
	meta := filepreview.Inspect(full)
	if meta.Err != "" || meta.IsDir || meta.Size > maxEditBytes {
		s.openPath(ws, full)
		return
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	f, err := os.Open(full)
	if err != nil {
		s.openPath(ws, full)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxEditBytes+1))
	if err != nil || len(b) > maxEditBytes || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		s.openPath(ws, full)
		return
	}
	buf := editor.NewBuffer(string(b))
	buf.SetLanguage(editor.LanguageFor(meta.Path))
	s.post(func() {
		if s.views[ws] != v {
			return
		}
		st := s.sideOf(v)
		id := fileTabID(meta.Path)
		st.ensurePreviews()
		fp := st.previews[id]
		if fp == nil || fp.edit == nil {
			fp = &filePreviewState{path: meta.Path, meta: meta, lineView: &terminalSource{state: editor.State{Buffer: buf, ReadOnly: true, LineNumbers: editor.LineNumbersOn}}}
			st.previews[id] = fp
		}
		s.sideOpen(v, sideTab{kind: tabFile, id: id, path: meta.Path})
		if fp.edit != nil {
			gotoTerminalLine(fp.edit.st, line, col)
		} else {
			gotoTerminalLine(&fp.lineView.state, line, col)
		}
	})
}

type terminalSource struct{ state editor.State }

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

func (s *Shell) terminalSourceView(c *ui.Context, pal *palette, v *wsView, tk *taskView, fp *filePreviewState) {
	st := &fp.lineView.state
	ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fp.meta.Name).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(fp.path)
		if ok, _ := s.editableFile(v, tk, fp.meta); ok && smallButton(c, btnSecondary, "编辑").Clicked() {
			s.beginEdit(v, tk)
			if fp.edit != nil {
				fp.edit.st.GoTo(st.CursorPos())
				fp.lineView = nil
			}
		}
		if smallButton(c, btnGhost, "预览").Clicked() {
			s.openPath(v.ws.ID, fp.path)
		}
	})
	editor.View(c, st).Grow(1)
}
