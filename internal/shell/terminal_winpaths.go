package shell

import (
	"math"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// MyGo finds paths printed with slashes: of C:\src\a.go:14:6 it hands over
// a.go:14:6, which in another folder is another file. The rest of the path is
// read back here, from the terminal's text around the link.

// terminalLinkOS is the system whose paths terminals print.
var terminalLinkOS = runtime.GOOS

// printedPath is a path as printed around a link, with its :line:col.
type printedPath struct {
	path string
	// spaced is the same from a root further left on the row, which only
	// counts when there is such a file: C:\Program Files\a.go.
	spaced []string
}

// printedPaths is what the link under the pointer may be part of.
func printedPaths(term *vterm.Terminal, link string) []printedPath {
	cols, _ := term.Size()
	at := -1
	// The link's cells tell its column, and that rows elsewhere with the
	// same name at another are not the one clicked.
	if hovered, _, r := term.HoveredLink(); hovered == link && ascii(link) && r.W > 0 {
		at = linkColumn(r, len(link))
	}
	return pathsAround(term.Text(), link, cols, at)
}

// linkColumn is the column a link of n cells starts at, the terminal's
// default padding (6 DIPs) left out.
func linkColumn(r ui.Rect, n int) int {
	return int(math.Round(float64((r.X - 6) / (r.W / float32(n)))))
}

func ascii(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r >= 0x80 }) < 0
}

var (
	driveRoot  = regexp.MustCompile(`(?:^|[^A-Za-z0-9])([A-Za-z]:[\\/])`)
	uncRoot    = regexp.MustCompile(`(?:^|[^\\:])(\\\\[^\\/\s]+\\)`)
	lineSuffix = regexp.MustCompile(`^[^\s"'<>|*?:(),;` + "`" + `\]}]*(?::\d+){0,2}`)
	// restOfLine goes on from a link cut within its :line:col.
	restOfLine = regexp.MustCompile(`^\d*(?::\d+)?`)
)

// pathsAround finds link in text, the terminal's, and the path around each
// place it is at: at column at of a terminal cols wide, unless -1.
func pathsAround(text, link string, cols, at int) []printedPath {
	var out []printedPath
	for from := 0; link != ""; {
		i := strings.Index(text[from:], link)
		if i < 0 {
			return out
		}
		i += from
		from = i + len(link)
		start := strings.LastIndexByte(text[:i], '\n') + 1
		before := text[start:i]
		if at >= 0 && cols > 0 && ascii(before) && len(before)%cols != at {
			continue
		}
		// a.go is no link in data.go, nor a.go:1 in a.go:14, but for a name
		// that the end of a row cuts.
		cut := func(n int) bool { return cols > 0 && (!ascii(before) || n%cols == 0) }
		if before != "" && nameByte(before[len(before)-1]) && nameByte(link[0]) && !cut(len(before)) ||
			from < len(text) && nameByte(text[from]) && !cut(len(before)+len(link)) {
			continue
		}
		p := pathAround(before, link, text[from:])
		if !slices.ContainsFunc(out, func(o printedPath) bool { return o.path == p.path && slices.Equal(o.spaced, p.spaced) }) {
			out = append(out, p)
		}
	}
	return out
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_@+-", c) >= 0
}

func pathAround(before, link, after string) printedPath {
	if nl := strings.IndexByte(after, '\n'); nl >= 0 {
		after = after[:nl]
	}
	if stripLine(link) != link {
		link += restOfLine.FindString(after)
	} else {
		link += strings.TrimRight(lineSuffix.FindString(after), ".!")
	}
	word := strings.LastIndexAny(before, " \t\"'<>|*?`") + 1
	near := before[word:]
	// Within the word, from its root, or else past an opening bracket and a
	// key as in (src\a.go or file=src\a.go.
	if i := lastRoot(near + link[:1]); i >= 0 {
		return printedPath{path: near[i:] + link}
	}
	p := printedPath{path: near[strings.LastIndexAny(near, "([{=,;:")+1:] + link}
	for end := len(before); ; {
		i := lastRoot(before[:end])
		if i < 0 {
			return p
		}
		rest := before[i+2:] // past the root's own colon or backslashes
		if strings.ContainsAny(rest, "<>:\"|?*\t") {
			return p
		}
		p.spaced = append(p.spaced, before[i:]+link)
		end = i
	}
}

// lastRoot is where the last root (C:\, \\server\) in s starts, or -1.
func lastRoot(s string) int {
	last := -1
	for _, re := range []*regexp.Regexp{driveRoot, uncRoot} {
		for at := 0; ; {
			m := re.FindStringSubmatchIndex(s[at:])
			if m == nil {
				break
			}
			last = max(last, at+m[2])
			at += m[3]
		}
	}
	return last
}

// windowsFiles resolves printed paths against the folder cwd: the one that
// exists, or those that do for the user to choose among. When none does it is
// the first, to say what is missing, and never a file of that name elsewhere.
func windowsFiles(printed []printedPath, cwd string, exists func(string) bool) []string {
	var found, missing []string
	add := func(list *[]string, p string) {
		if !slices.ContainsFunc(*list, func(o string) bool { return strings.EqualFold(o, p) }) {
			*list = append(*list, p)
		}
	}
	for _, p := range printed {
		hit := false
		for _, spaced := range p.spaced {
			full := windowsAbs(cwd, spaced)
			if file, _, _ := terminalPosition(full); exists(file) {
				add(&found, full)
				hit = true
				break
			}
		}
		if hit {
			continue
		}
		full := windowsAbs(cwd, p.path)
		if file, _, _ := terminalPosition(full); exists(file) {
			add(&found, full)
		} else {
			add(&missing, full)
		}
	}
	if len(found) == 0 && len(missing) > 0 {
		return missing[:1]
	}
	return found
}

// windowsAbs is p, with its :line:col, from the folder cwd, as a Windows path
// on any system.
func windowsAbs(cwd, p string) string {
	if strings.HasPrefix(p, "~/") {
		return p // openTerminalFile knows the home folder
	}
	file := stripLine(p)
	suffix := p[len(file):]
	file = strings.ReplaceAll(file, `\`, "/")
	cwd = strings.ReplaceAll(cwd, `\`, "/")
	drive := func(s string) bool { return len(s) > 1 && s[1] == ':' }
	switch {
	case drive(file) || strings.HasPrefix(file, "//"):
	case strings.HasPrefix(file, "/") && drive(cwd):
		file = cwd[:2] + file // from the root of the current drive
	default:
		file = cwd + "/" + file
	}
	unc := strings.HasPrefix(file, "//")
	file = path.Clean(file)
	if unc {
		file = "/" + file
	}
	return strings.ReplaceAll(file, "/", `\`) + suffix
}

// terminalFilesDialog asks which of the files a clicked name may be to open:
// the same name at the same column, in rows of different folders.
func (s *Shell) terminalFilesDialog(c *ui.Context, pal *palette, v *wsView, a *terminalTools) {
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("terminal-files").Width(480).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip().Label(tx("选择要打开的文件"))
		ui.Column(c).Padding(20).Gap(12).Children(func() {
			heading(c, tx("选择要打开的文件"), headingCard)
			ui.Text(c, tx("终端里有多个同名文件")).FontSize(13).TextColor(pal.subtle)
			ui.Scroll(c).MaxHeight(216).Children(func() {
				for _, file := range a.files {
					if button(c.Key(file), btnGhost, file).Tooltip(file).Clicked() {
						s.openTerminalFile(v, "", file)
						open = false
					}
				}
			})
			ui.Row(c).Justify(ui.End).Children(func() {
				if button(c, btnGhost, tx("取消")).Clicked() {
					open = false
				}
			})
		})
	})
	if !open {
		a.files = nil
	}
}
