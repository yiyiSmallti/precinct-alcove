package shell

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// composerAttach are the files waiting to go with a composer's next
// message, by the composer's input (UI thread), as composerGen is kept: a
// task's box and the workspace home's draft each have their own.
var composerAttach = map[*string][]string{}

// attachHead opens the list of files a message carried, after its text.
// The runtime takes only the text of a message, so the files go as paths
// it reads with its file tool (which sees images, too); the conversation
// reads the list back to show them.
const attachHead = "[附件：已复制到下面的路径，用读取文件工具查看]"

// canAttach reports whether a task's composer offers files: they are copied
// on this device, so a window showing another device's tasks does not.
func (s *Shell) canAttach() bool {
	return s.PickFiles != nil && s.App != nil && !s.isRemote()
}

// pickAttachments asks for files to go with input's next message.
func (s *Shell) pickAttachments(input *string) {
	if s.PickFiles == nil {
		return
	}
	go func() {
		paths, err := s.PickFiles()
		if err != nil || len(paths) == 0 {
			return
		}
		s.post(func() {
			for _, p := range paths {
				if !slices.Contains(composerAttach[input], p) {
					composerAttach[input] = append(composerAttach[input], p)
				}
			}
		})
	}()
}

// addToMessage is the ＋ of a task's composer: the files that go with the
// message, and the choice to run the new task in a copy of the folder. The
// copy is no chip of its own — worktreeMark says it is on.
func (s *Shell) addToMessage(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string) {
	hasFiles, newTask := s.canAttach(), tk == nil
	if !hasFiles && !newTask {
		return
	}
	b := composerSquare(c, pal, icPlus, "加到这条消息")
	b.PopoverMenuButton(func(mn *ui.Menu) {
		if hasFiles {
			if mn.Item("添加附件…").Chosen() {
				s.pickAttachments(input)
			}
		}
		if newTask {
			if hasFiles {
				mn.Separator()
			}
			why := s.worktreeReason(v)
			it := mn.Item("在独立副本里做").Checked(v.draftWorktree && why == "")
			if why != "" {
				it.Disabled(true)
				mn.Item("不能用独立副本：" + why).Disabled(true)
			} else if it.Chosen() {
				v.draftWorktree = !v.draftWorktree
			}
		}
	})
	s.pendingAttachments(c, pal, input)
}

// pendingAttachments are the files waiting to go with a message, each with
// its picture or type and a way to take it off, after the ＋ that added them.
func (s *Shell) pendingAttachments(c *ui.Context, pal *palette, input *string) {
	files := composerAttach[input]
	if len(files) == 0 {
		return
	}
	drop := -1
	for i, p := range files {
		name := filepath.Base(p)
		chipButton(c, pal, "attach:"+p, name, false).Height(composerCtlH).MinWidth(0).Shrink(1).Padding(2, 8, 2, 4).Children(func() {
			s.fileThumb(c, pal, p, 20)
			ui.Text(c, name).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(160).Tooltip(p)
			if smallIconButton(c, pal, icX, "移除 "+name).Clicked() {
				drop = i
			}
		})
	}
	if drop >= 0 {
		composerAttach[input] = slices.Delete(files, drop, drop+1)
		if len(composerAttach[input]) == 0 {
			delete(composerAttach, input)
		}
	}
}

// withAttachments copies the files waiting on input into a folder of their
// own in Alcove's data and puts their paths after text, under attachHead.
// The files stay waiting if one cannot be copied.
func (s *Shell) withAttachments(input *string, text string) (string, error) {
	files := composerAttach[input]
	if len(files) == 0 {
		return text, nil
	}
	dir := filepath.Join(s.App.Layout.Root, "attachments", time.Now().Format("20060102")+"-"+newID()[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var b strings.Builder
	if strings.TrimSpace(text) == "" {
		text = "请看附件。"
	}
	b.WriteString(text)
	b.WriteString("\n\n" + attachHead)
	used := map[string]bool{}
	for _, p := range files {
		name := filepath.Base(p)
		for n := 2; used[name]; n++ {
			ext := filepath.Ext(filepath.Base(p))
			name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(filepath.Base(p), ext), n, ext)
		}
		used[name] = true
		dst := filepath.Join(dir, name)
		if err := copyFile(p, dst); err != nil {
			return "", fmt.Errorf("复制不了附件 %s：%w", filepath.Base(p), err)
		}
		b.WriteString("\n- " + dst)
	}
	delete(composerAttach, input)
	return b.String(), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil {
		return err
	} else if fi.IsDir() {
		return fmt.Errorf("是文件夹，不是文件")
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// splitAttachments parts a user message into what was said and the files
// it carried (withAttachments).
func splitAttachments(text string) (body string, files []string) {
	i := strings.LastIndex(text, "\n\n"+attachHead+"\n")
	if i < 0 {
		return text, nil
	}
	for _, line := range strings.Split(text[i+len(attachHead)+3:], "\n") {
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok || !filepath.IsAbs(p) {
			return text, nil
		}
		files = append(files, p)
	}
	return text[:i], files
}

// userAttachments draws the files a user message carried, at its right:
// pictures as pictures, other files by name and type; a click opens one.
func (s *Shell) userAttachments(c *ui.Context, pal *palette, v *wsView, files []string) {
	if len(files) == 0 {
		return
	}
	ui.Row(c).Key("attached").Gap(6).Wrap().Justify(ui.End).Children(func() {
		for _, p := range files {
			name := filepath.Base(p)
			if isImagePath(p) {
				if img := s.thumbFile(p); img != nil {
					b := ui.Box(c).Key(p).Size(120, 120).Radius(10).Clip().Shrink(0).Label(name).Tooltip(name).Cursor(ui.CursorPointer).Focusable()
					b.Children(func() { ui.Image(c, img).Fit(ui.Cover).Size(120, 120) })
					if b.Clicked() {
						s.openPath(v.ws.ID, p)
					}
					continue
				}
			}
			r := ui.Row(c).Key(p).Gap(8).Padding(7, 10).Radius(radL).Border(1, pal.hairline).Background(pal.code).AlignItems(ui.Center).
				Label(name).Tooltip(p).Cursor(ui.CursorPointer).Focusable().MaxWidth(260)
			if r.Hovered() {
				r.Background(pal.hover)
			}
			r.Children(func() {
				fileTypeIcon(c, pal, p, 16)
				ui.Text(c, name).FontSize(12.5).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				fileTypeTag(c, pal, p)
			})
			if r.Clicked() {
				s.openPath(v.ws.ID, p)
			}
		}
	})
}

// fileThumb is a file's picture at size, or the mark of its kind.
func (s *Shell) fileThumb(c *ui.Context, pal *palette, p string, size float32) {
	if isImagePath(p) {
		if img := s.thumbFile(p); img != nil {
			ui.Box(c).Size(size, size).Radius(5).Clip().Shrink(0).Children(func() { ui.Image(c, img).Fit(ui.Cover).Size(size, size) })
			return
		}
	}
	ui.Box(c).Size(size, size).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		fileTypeIcon(c, pal, p, 14)
	})
}

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true}

func isImagePath(p string) bool { return imageExts[strings.ToLower(filepath.Ext(p))] }

// The marks of the kinds of files, each a page with what it holds on it.
const filePage = `<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>`

var (
	icFileCode    = icon(filePage + `<path d="m10 12-2 2.5 2 2.5M14 12l2 2.5-2 2.5"/>`)
	icFileText    = icon(filePage + `<path d="M9 13h6M9 17h4"/>`)
	icFileData    = icon(filePage + `<path d="M8.5 12h7v6h-7zM8.5 15h7M12 12v6"/>`)
	icFileConfig  = icon(filePage + `<circle cx="12" cy="15" r="2"/><path d="M12 11.5v1.5M12 17v1.5M8.5 15H10M14 15h1.5"/>`)
	icFilePDF     = icon(filePage + `<path d="M9 18v-5h2a1.5 1.5 0 0 1 0 3H9"/><path d="M14.5 13v5"/>`)
	icFileArchive = icon(filePage + `<path d="M11 8h2M11 11h2M11 14h2"/><rect x="10.5" y="16" width="3" height="3" rx="0.5"/>`)
	icFileMedia   = icon(filePage + `<path d="m10.5 12 4 2.5-4 2.5z"/>`)
	icFileStyle   = icon(filePage + `<path d="M9 17c1.5 0 2-1 2-2l3.5-3.5"/><circle cx="9.5" cy="16.5" r="0.5"/>`)
	icFileWeb     = icon(filePage + `<circle cx="12" cy="15" r="3"/><path d="M9 15h6M12 12c1 1 1 5 0 6"/>`)
)

// fileKinds sort types into the kinds that have a mark of their own.
var fileKinds = map[*ui.SVG][]string{
	icFileCode: {"GO", "TS", "TSX", "JS", "JSX", "MJS", "CJS", "PY", "RS", "SWIFT", "JAVA", "KT", "C", "H", "CPP", "CC",
		"HPP", "M", "MM", "RB", "PHP", "CS", "VUE", "SVELTE", "LUA", "DART", "SCALA", "ZIG", "SQL", "JSP"},
	icFileText:    {"MD", "MDX", "TXT", "RST", "DOC", "DOCX", "RTF", "LICENSE", "LOG", "TEX"},
	icFileData:    {"JSON", "JSONL", "CSV", "TSV", "XLS", "XLSX", "XML", "PARQUET", "DB", "SQLITE"},
	icFileConfig:  {"YAML", "YML", "TOML", "INI", "ENV", "CONF", "CFG", "LOCK", "GO MOD", "GO SUM", "GIT", "DOCKER", "MAKE", "PLIST", "PROPERTIES"},
	icFilePDF:     {"PDF"},
	icFileArchive: {"ZIP", "TGZ", "GZ", "TAR", "BZ2", "XZ", "7Z", "RAR", "DMG", "JAR"},
	icFileMedia:   {"MP4", "MOV", "WEBM", "MKV", "AVI", "MP3", "WAV", "M4A", "FLAC", "OGG"},
	icFileStyle:   {"CSS", "SCSS", "SASS", "LESS"},
	icFileWeb:     {"HTML", "HTM"},
	icImage:       {"PNG", "JPG", "JPEG", "GIF", "WEBP", "BMP", "SVG", "ICO", "HEIC", "TIFF"},
	icTerminal:    {"SH", "BASH", "ZSH", "FISH", "PS1", "BAT", "CMD"},
}

var fileKindOf = func() map[string]*ui.SVG {
	m := map[string]*ui.SVG{}
	for ic, types := range fileKinds {
		for _, t := range types {
			m[t] = ic
		}
	}
	return m
}()

// fileIcon is the mark of a file's kind: code, text, data, settings, a
// picture, a script and so on; a plain page for the rest.
func fileIcon(p string) *ui.SVG {
	if ic, ok := fileKindOf[fileType(p)]; ok {
		return ic
	}
	return icFile
}

// fileTypeIcon draws a file's mark in its type's tone (fileTypeColors),
// the rest in muted.
func fileTypeIcon(c *ui.Context, pal *palette, p string, size float32) ui.Element {
	col, ok := fileTypeColors[fileType(p)]
	if !ok {
		col = pal.subtle
	}
	return ui.Icon(c, fileIcon(p)).Size(size, size).TextColor(col).Shrink(0)
}

// fileNames are the types of files known by their whole name.
var fileNames = map[string]string{
	"dockerfile": "DOCKER", "makefile": "MAKE", "go.mod": "GO MOD", "go.sum": "GO SUM",
	"license": "LICENSE", ".gitignore": "GIT", "package.json": "JSON", "agents.md": "MD", "claude.md": "MD",
}

// fileType is a file's type in a short word: its extension in capitals, or
// what its name says (Dockerfile); "" for a file with neither.
func fileType(p string) string {
	base := strings.ToLower(filepath.Base(p))
	if t, ok := fileNames[base]; ok {
		return t
	}
	ext := strings.TrimPrefix(filepath.Ext(base), ".")
	if ext == "" || len(ext) > 8 {
		return ""
	}
	return strings.ToUpper(ext)
}

// fileTypeColors give the common kinds a tone of their own, so a list of
// changed files reads by kind at a glance; the rest stay quiet.
var fileTypeColors = map[string]ui.Color{
	"GO": ui.Hex("#00ADD8"), "TS": ui.Hex("#3178C6"), "TSX": ui.Hex("#3178C6"), "JS": ui.Hex("#C9A400"),
	"JSX": ui.Hex("#C9A400"), "MJS": ui.Hex("#C9A400"), "PY": ui.Hex("#3776AB"), "RS": ui.Hex("#CE422B"),
	"SWIFT": ui.Hex("#F05138"), "MD": ui.Hex("#6E7781"), "JSON": ui.Hex("#8A6D3B"), "YAML": ui.Hex("#CB171E"),
	"YML": ui.Hex("#CB171E"), "HTML": ui.Hex("#E34F26"), "CSS": ui.Hex("#663399"), "SQL": ui.Hex("#336791"),
	"SH": ui.Hex("#4EAA25"), "PNG": ui.Hex("#9B59B6"), "JPG": ui.Hex("#9B59B6"), "JPEG": ui.Hex("#9B59B6"),
	"SVG": ui.Hex("#9B59B6"), "GIF": ui.Hex("#9B59B6"), "WEBP": ui.Hex("#9B59B6"), "PDF": ui.Hex("#D93025"),
	"JAVA": ui.Hex("#B07219"), "KT": ui.Hex("#A97BFF"), "C": ui.Hex("#555555"), "H": ui.Hex("#555555"),
	"CPP": ui.Hex("#F34B7D"), "VUE": ui.Hex("#41B883"), "TOML": ui.Hex("#9C4221"),
	"CSV": ui.Hex("#217346"), "TSV": ui.Hex("#217346"), "XLSX": ui.Hex("#217346"), "XLS": ui.Hex("#217346"),
	"DOCX": ui.Hex("#2B579A"), "DOC": ui.Hex("#2B579A"), "TXT": ui.Hex("#6E7781"), "ZIP": ui.Hex("#8E6A3A"),
	"TGZ": ui.Hex("#8E6A3A"), "GZ": ui.Hex("#8E6A3A"), "MP4": ui.Hex("#D35400"), "MOV": ui.Hex("#D35400"),
	"MP3": ui.Hex("#D35400"), "WAV": ui.Hex("#D35400"), "SCSS": ui.Hex("#C6538C"), "RB": ui.Hex("#CC342D"),
	"PHP": ui.Hex("#777BB4"), "DOCKER": ui.Hex("#2496ED"), "GO MOD": ui.Hex("#00ADD8"), "GO SUM": ui.Hex("#00ADD8"),
	"ZSH": ui.Hex("#4EAA25"), "BASH": ui.Hex("#4EAA25"), "XML": ui.Hex("#8A6D3B"), "JSONL": ui.Hex("#8A6D3B"),
}

// fileTypeTag is a file's type as a small capsule beside its name.
func fileTypeTag(c *ui.Context, pal *palette, p string) {
	typ := fileType(p)
	if typ == "" {
		return
	}
	col, ok := fileTypeColors[typ]
	if !ok {
		col = c.Theme().TextMuted
	}
	ui.Text(c, typ).FontSize(9.5).FontWeight(600).Font(pal.mono).Padding(1, 5).Radius(radS).Shrink(0).SingleLine().
		TextColor(tagInk(c.Theme(), pal, col)).Background(col.Alpha(0.12)).Label("类型 " + typ)
}
