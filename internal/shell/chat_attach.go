package shell

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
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

// Older peers must never receive a controller-local file path.
func (s *Shell) canAttach() bool {
	return s.PickFiles != nil && s.App != nil && (!s.isRemote() || s.canControlDesktop() && s.remote.activeSnap != nil && s.remote.activeSnap.DesktopEpoch != "")
}

func (s *Shell) draftFiles(input *string) composerFiles {
	if !s.canAttach() {
		return composerFiles{}
	}
	return s.imageFiles(func() int { return len(composerAttach[input]) }, 0, func(path string, _ int64) {
		if !slices.Contains(composerAttach[input], path) {
			composerAttach[input] = append(composerAttach[input], path)
		}
	})
}

// imageFiles accepts Finder image files or a screenshot. Only files we
// create are disposable. Picked files must survive removal and sending.
func (s *Shell) imageFiles(count func() int, limit int, add func(string, int64)) composerFiles {
	return composerFiles{
		pending: func() bool { return count() != 0 },
		paste: func(svc ui.Services) bool {
			if s.App == nil || s.isRemote() && !s.canAttach() {
				return false
			}
			data := svc.ReadClipboardData(transfer.FileList, transfer.PNG)
			if len(data.Items()) == 0 {
				return false
			}
			paths, _ := data.Files()
			if limit > 0 && count()+max(1, len(paths)) > limit {
				s.notice = fmt.Sprintf(tx("一条消息最多添加 %d 个附件"), limit)
				return true
			}
			if len(paths) > 0 {
				var sizes []int64
				for _, path := range paths {
					if !isImagePath(path) {
						return false
					}
					info, err := os.Stat(path)
					if err != nil || !info.Mode().IsRegular() {
						s.notice = tx("无法读取图片：") + filepath.Base(path)
						return true
					}
					sizes = append(sizes, info.Size())
				}
				for i, path := range paths {
					add(path, sizes[i])
				}
				return true
			}
			img, err := data.Read(transfer.PNG)
			if err != nil || len(img) == 0 {
				return false
			}
			path, err := s.stageImage(img)
			if err != nil {
				s.notice = tx("粘贴图片失败：") + describe(err)
				return true
			}
			add(path, int64(len(img)))
			return true
		},
	}
}

func (s *Shell) stageImage(img []byte) (string, error) {
	dir := filepath.Join(s.App.Layout.Root, "draft-images")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "粘贴-*.png")
	if err != nil {
		return "", err
	}
	_, err = f.Write(img)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	if s.pasted == nil {
		s.pasted = make(map[string]bool)
	}
	s.pasted[f.Name()] = true
	return f.Name(), nil
}

// Only our private staging directory contains disposable screenshots.
// A file selected from a user's folder never becomes ours on restore.
func (s *Shell) restoreImages(files []string) {
	for _, path := range files {
		if filepath.Dir(path) == filepath.Join(s.App.Layout.Root, "draft-images") && strings.HasPrefix(filepath.Base(path), "粘贴-") && filepath.Ext(path) == ".png" {
			if s.pasted == nil {
				s.pasted = make(map[string]bool)
			}
			s.pasted[path] = true
		}
	}
}

func (s *Shell) releaseImage(path string) {
	if s.pasted[path] {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			s.notice = tx("清理粘贴图片失败：") + describe(err)
			return
		}
		delete(s.thumbs, path)
		delete(s.pasted, path)
	}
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

// The composer's ＋ offers attachments, visual reply formats and the
// new task's worktree status.
func (s *Shell) addToMessage(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string) {
	hasFiles, newTask := s.canAttach(), tk == nil
	b := composerSquare(c, pal, icPlus, tx("加到这条消息"))
	b.PopoverMenuButton(func(mn *ui.Menu) {
		if hasFiles {
			if mn.Item(tx("添加附件…")).Chosen() {
				s.pickAttachments(input)
			}
		}
		if s.canVault(v, tk) && mn.Item(tx("保险库…")).Chosen() {
			s.openVault(v, input)
		}
		visualMenu(mn, input)
		if newTask {
			mn.Separator()
			// Every new task runs in its own worktree where the folder can
			// grow one; the menu only says which it will be.
			if why := s.worktreeReason(v); why != "" {
				mn.Item(tx("不能用独立副本：") + why).Disabled(true)
			} else {
				mn.Item(tx("在自己的独立副本里做")).Checked(true).Disabled(true)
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
		chipButton(c, pal, "attach:"+p, name, false).MinWidth(0).Shrink(1).Padding(2, 8, 2, 4).Children(func() {
			s.fileThumb(c, pal, p, 22)
			ui.Text(c, name).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(160).Tooltip(p)
			if smallIconButton(c, pal, icX, tx("移除 ")+name).Clicked() {
				drop = i
			}
		})
	}
	if drop >= 0 {
		s.releaseImage(files[drop])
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
			return "", fmt.Errorf(tx("复制不了附件 %s：%w"), filepath.Base(p), err)
		}
		b.WriteString("\n- " + dst)
	}
	for _, p := range files {
		s.releaseImage(p)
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
		return fmt.Errorf("%s", tx("是文件夹，不是文件"))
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
		if !ok || !(filepath.IsAbs(p) || strings.HasPrefix(p, "/") || len(p) > 2 && p[1:3] == ":\\") {
			return text, nil
		}
		files = append(files, p)
	}
	return text[:i], files
}

// attachmentPicture shows the full frame of a screenshot. Multiple files
// use smaller previews so a row can still wrap in a narrow conversation.
func (s *Shell) attachmentPicture(c *ui.Context, ws, path, name string, single bool) bool {
	if s.isRemote() || !isImagePath(path) {
		return false
	}
	img := s.thumbFile(path)
	w, h := ui.ImageSize(img)
	if w <= 0 || h <= 0 {
		return false
	}
	var maxW, maxH float32 = 176, 132
	if single {
		maxW, maxH = 280, 200
	}
	scale := min(1, maxW/w, maxH/h)
	w, h = w*scale, h*scale
	b := ui.Box(c).Key(path).Size(w, h).MaxWidthPercent(100).Radius(radL).Clip().Shrink(0).Label(name).Tooltip(name).Cursor(ui.CursorPointer).Focusable()
	b.Children(func() { ui.Image(c, img).Fit(ui.Contain).WidthPercent(100).HeightPercent(100) })
	if b.Clicked() {
		s.openPath(ws, path)
	}
	return true
}

// userAttachments draws the files a user message carried. A bot chat has
// no workspace and can only resolve paths copied into local attachments.
func (s *Shell) userAttachments(c *ui.Context, pal *palette, v *wsView, files []string) {
	if len(files) == 0 {
		return
	}
	ws := ""
	if v != nil {
		ws = v.ws.ID
	}
	ui.Row(c).Key("attached").Gap(4).Wrap().Justify(ui.End).MaxWidthPercent(100).Children(func() {
		for _, p := range files {
			name := filepath.Base(p)
			if s.isRemote() || v == nil && (s.App == nil || !pathWithin(filepath.Clean(p), filepath.Join(s.App.Layout.Root, "attachments"))) {
				ui.Text(c, filepath.Base(strings.ReplaceAll(p, "\\", "/"))).FontSize(12.5).Tooltip(p).Selectable()
				continue
			}
			if s.attachmentPicture(c, ws, p, name, len(files) == 1) {
				continue
			}
			r := ui.Row(c).Key(p).Gap(8).Padding(8, 8).Radius(radL).Border(1, pal.hairline).Background(pal.code).AlignItems(ui.Center).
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
				s.openPath(ws, p)
			}
		}
	})
}

// fileThumb is a file's picture at size, or the mark of its kind.
func (s *Shell) fileThumb(c *ui.Context, pal *palette, p string, size float32) {
	if isImagePath(p) {
		if img := s.thumbFile(p); img != nil {
			ui.Box(c).Size(size, size).Radius(radS).Clip().Shrink(0).Children(func() { ui.Image(c, img).Fit(ui.Cover).Size(size, size) })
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
	return ui.Icon(c, pal.fileIcon(p)).Size(size, size).TextColor(col).Shrink(0)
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
	ui.Text(c, typ).FontSize(10.5).FontWeight(600).Font(pal.mono).Padding(1, 4).Radius(radS).Shrink(0).SingleLine().
		TextColor(tagInk(c.Theme(), pal, col)).Background(col.Alpha(0.12)).Label(tx("类型 ") + typ)
}
