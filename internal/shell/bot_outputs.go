package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// Use only the runs already attributed to this conversation. A directory
// shared with other tasks is not itself evidence of a delivery.
type botOutputSource struct {
	task              *taskView
	dir, title, reply string
	updated           time.Time
	steps             int
}

func (s *Shell) outputSources(ct app.Contact, w botWorkView) []botOutputSource {
	if s.App == nil || s.isRemote() || ct.Home != s.App.Identity.ID {
		return nil
	}
	var sources []botOutputSource
	add := func(v *wsView, tk *taskView, title, reply string, at time.Time) {
		if v == nil || v.ws.OwnerName() != workspace.Personal {
			return
		}
		dir, steps := v.ws.Dir, 0
		if tk != nil {
			if tk.meta.PendingWorktree != nil || tk.session == nil {
				return
			}
			dir, steps = taskDir(v, tk), len(tk.session.Entries)
			title, reply, at = taskTitle(tk), lastTurn(tk.session).Reply, tk.meta.UpdatedAt
		}
		if filepath.IsAbs(dir) && (tk != nil || reply != "") {
			sources = append(sources, botOutputSource{tk, dir, title, reply, at, steps})
		}
	}
	for _, j := range w.jobs {
		if j.state == markDone {
			add(j.v, j.task, "", "", time.Time{})
		}
	}
	for i := range w.cards {
		it := &w.cards[i]
		if it.State != board.Done || it.Project != nil || it.Home != ct.Home {
			continue
		}
		var reply string
		if it.Deliverable != nil {
			reply = it.Deliverable.Summary + "\n" + it.Deliverable.URL
		} else if n := len(it.Runs); n > 0 {
			reply = it.Runs[n-1].Result
		}
		add(s.views[it.WorkspaceID], nil, it.Title, reply, it.UpdatedAt)
		for _, run := range cardSessions(it) {
			if v := s.views[run.WorkspaceID]; v != nil {
				if tk := v.tasks[run.SessionID]; tk != nil {
					if state, _ := s.sessionMark(v, tk, false); state == markDone {
						add(v, tk, "", "", time.Time{})
					}
				}
			}
		}
	}
	slices.SortStableFunc(sources, func(a, b botOutputSource) int { return b.updated.Compare(a.updated) })
	// Match the history window and avoid retaining older task views.
	clear(sources[min(len(sources), 6):])
	return sources[:min(len(sources), 6)]
}

type botOutput struct {
	root, rel, title string
	task             *taskView
	duplicate        bool
	info             os.FileInfo
}

type botOutputList struct {
	sources  []botOutputSource
	files    []botOutput
	expanded bool
}

// The UI owns the sessions. Copy the evidence before asking the disk, and
// discard late replies after a rerun, removal or manual refresh.
func (s *Shell) loadBotOutputs(ch *botChat, sources []botOutputSource) {
	if ch.outputs != nil && slices.Equal(ch.outputs.sources, sources) {
		return
	}
	list := &botOutputList{sources: sources}
	ch.outputs = list
	if len(sources) == 0 {
		return
	}
	paths := make([][]string, len(sources))
	for i, src := range sources {
		if src.task != nil {
			for _, f := range src.task.changes().files {
				if f.created && !f.deleted && !f.outside && outputRank(f.path) >= 0 {
					paths[i] = append(paths[i], f.path)
				}
			}
		}
	}
	go func() {
		var files []botOutput
		seen := map[string]bool{}
		names := map[string]int{}
		for i, src := range sources {
			for _, f := range findBotOutputs(src.dir, src.reply, paths[i]) {
				path := filepath.Join(f.root, f.rel)
				if !seen[path] {
					seen[path] = true
					f.title, f.task = src.title, src.task
					names[f.info.Name()]++
					files = append(files, f)
				}
			}
		}
		for i := range files {
			files[i].duplicate = names[files[i].info.Name()] > 1
		}
		s.post(func() {
			if ch.outputs == list {
				list.files = files
			}
		})
	}()
}

// Only user-facing formats, never launchers, scripts or tool internals.
func outputRank(name string) int {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip", ".7z", ".tar", ".gz", ".rar":
		return 0
	case ".pdf", ".doc", ".docx", ".ppt", ".pptx", ".xls", ".xlsx", ".odt", ".ods", ".odp":
		return 1
	case ".html", ".htm":
		if strings.EqualFold(filepath.Base(name), "index.html") {
			return 2
		}
		return 4
	case ".md", ".txt", ".csv", ".rtf", ".epub":
		return 3
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".mp4", ".mov", ".mp3", ".wav", ".m4a":
		return 5
	}
	return -1
}

// A path in a report is a hint, not permission to leave the workspace.
// Reject hidden components, links and application bundles even on re-open.
func outputStat(root *os.Root, rel string) (os.FileInfo, bool) {
	if !filepath.IsLocal(rel) || rel == "." || strings.ContainsFunc(rel, unicode.IsControl) {
		return nil, false
	}
	var path string
	var info os.FileInfo
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(part, ".") || strings.Contains(part, ":") {
			return nil, false
		}
		path = filepath.Join(path, part)
		var err error
		info, err = root.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
		if info.IsDir() {
			switch strings.ToLower(filepath.Ext(part)) {
			case ".app", ".bundle", ".workflow", ".plugin", ".pkg", ".action":
				return nil, false
			}
		}
	}
	return info, info.IsDir() || info.Mode().IsRegular() && info.Mode()&0111 == 0 && outputRank(rel) >= 0
}

var outputMention = regexp.MustCompile(`「([^」\n]+)」|“([^”\n]+)”|` + "`([^`\\n]+)`" + `|\]\(([^)\n]+)\)|"([^"\n]+)"`)

// Reports often give a quoted project directory and then short names such
// as frontend/index.html or a PDF under materials/. Inspect only named
// directories, with bounded work even in a large existing workspace.
func findBotOutputs(dir, reply string, writes []string) []botOutput {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	var files []botOutput
	var folders []string
	seen := map[string]bool{}
	add := func(path string, named bool) {
		if len(seen) >= 256 || len(files) >= 32 {
			return
		}
		rel, ok := safeTaskRel(dir, path)
		if !ok || seen[rel] {
			return
		}
		seen[rel] = true
		info, ok := outputStat(root, rel)
		if !ok {
			return
		}
		if info.IsDir() {
			if !named || len(folders) >= 8 {
				return
			}
			folders = append(folders, rel)
		}
		files = append(files, botOutput{root: dir, rel: rel, info: info})
	}
	for _, match := range outputMention.FindAllStringSubmatch(reply, 64) {
		if path, _, ok := linkedFile(strings.Join(match[1:], "")); ok {
			add(path, true)
		}
	}
	// A quoted name with spaces is one path, not also its last word.
	plain := outputMention.ReplaceAllString(reply, " ")
	for _, word := range strings.FieldsFunc(plain, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("，。：、；（）【】「」“”()[],;*|\x60", r)
	}) {
		word = strings.TrimSuffix(word, ".")
		if path, _, ok := linkedFile(word); ok && (outputRank(path) >= 0 || strings.HasSuffix(path, "/")) {
			add(path, true)
		}
	}
	for i := 0; i < len(folders); i++ {
		folder := folders[i]
		d, err := root.Open(folder)
		if err != nil {
			continue
		}
		children, _ := d.ReadDir(256)
		d.Close()
		for _, child := range children {
			name := child.Name()
			if child.IsDir() {
				if !strings.Contains(reply, name+"/") {
					continue
				}
			} else if outputRank(name) < 0 || !strings.Contains(reply, name) {
				continue
			}
			add(filepath.Join(folder, name), true)
		}
	}
	for _, path := range writes {
		add(path, false)
	}
	rank := func(f botOutput) int {
		if f.info.IsDir() {
			if filepath.Dir(f.rel) == "." {
				return -1
			}
			return 6
		}
		return outputRank(f.rel)
	}
	slices.SortStableFunc(files, func(a, b botOutput) int {
		if diff := rank(a) - rank(b); diff != 0 {
			return diff
		}
		return strings.Compare(a.rel, b.rel)
	})
	return files
}

// Check the same entry still exists before handing a path to the system.
func (s *Shell) useBotOutput(ch *botChat, file botOutput, reveal bool) {
	list := ch.outputs
	go func() {
		root, err := os.OpenRoot(file.root)
		if err == nil {
			defer root.Close()
			if info, ok := outputStat(root, file.rel); ok && os.SameFile(info, file.info) {
				path := filepath.Join(file.root, file.rel)
				if reveal {
					s.Reveal(path)
				} else {
					s.openDefault(path)
				}
				return
			}
		}
		s.post(func() {
			if ch.outputs == list {
				ch.outputs = nil
				s.notice = tx("文件已不在了")
			}
		})
	}()
}

func (list *botOutputList) forTask(task *taskView) int {
	if list == nil {
		return -1
	}
	return slices.IndexFunc(list.files, func(f botOutput) bool { return f.task == task })
}

const visibleBotOutputs = 5

func (s *Shell) botOutputsPanel(c *ui.Context, pal *palette, ch *botChat) {
	list := ch.outputs
	if list == nil || len(list.files) == 0 {
		return
	}
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		heading(c, tx("任务产物"), headingCard)
		ui.Text(c, strconv.Itoa(len(list.files))).FontSize(12).TextColor(pal.subtle).Grow(1)
		if smallIconButton(c, pal, icReload, tx("刷新文件")).Clicked() {
			ch.outputs = nil
		}
	})

	cardBox(c, pal, cardPlain).Key("outputs").Padding(12).Gap(8).Children(func() {
		for i, file := range list.files {
			if !list.expanded && i == visibleBotOutputs {
				break
			}
			if i == 0 || file.title != list.files[i-1].title || file.root != list.files[i-1].root {
				ui.Text(c, file.title).FontWeight(600).FontSize(12).SingleLine().Ellipsis("…").Tooltip(file.title)
			}
			path := filepath.Join(file.root, file.rel)
			ui.Row(c).Key(path).Gap(8).AlignItems(ui.Center).Children(func() {
				info := file.info
				detail := tx("文件夹")
				if info.IsDir() {
					ui.Icon(c, icFolder).Size(18, 18).TextColor(c.Theme().Accent).Shrink(0)
				} else {
					fileTypeIcon(c, pal, file.rel, 18)
					detail = fileType(file.rel) + " · " + formatBytes(info.Size())
				}
				name := info.Name()
				if file.duplicate {
					detail = filepath.Base(filepath.Dir(path)) + " · " + detail
				}
				label := ui.Column(c).Grow(1).MinWidth(0).Gap(2).Tooltip(path)
				// Keep the extension and version visible even in a narrow rail.
				if width := label.LayoutBounds().W; width > 0 {
					fits := func(text string) bool {
						w, _ := c.MeasureText(0, ui.Span{Text: text, Size: 12})
						return w <= width-2
					}
					if !fits(name) {
						name = middleCut(name, fits)
					}
				}
				label.Children(func() {
					ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…")
					ui.Text(c, detail).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				})
				if s.OpenPath != nil && smallButton(c, btnSecondary, tx("打开")).Tooltip(path).Clicked() {
					s.useBotOutput(ch, file, false)
				}
				if s.Reveal != nil && smallIconButton(c, pal, icFolder, tx("在文件夹中显示")).Clicked() {
					s.useBotOutput(ch, file, true)
				}
			})
		}
		if len(list.files) > visibleBotOutputs {
			word := tx("显示全部")
			if list.expanded {
				word = tx("收起")
			}
			if smallButton(c, btnGhost, word).AlignSelf(ui.Start).Clicked() {
				list.expanded = !list.expanded
			}
		}
	})
}
