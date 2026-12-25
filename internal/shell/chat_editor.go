package shell

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

type chatEditor struct {
	recalled, historyID string
	query, dismissed    string
	selected            int
	reveal              bool
	caret               int
	setCaret            bool
	focused             bool // the box had the keyboard in the last frame
	spell               areaSpell
}

type mention struct{ kind, name, ref string }

func (m mention) token() string {
	label := m.name
	if m.ref != "" {
		label += " · " + m.ref
	}
	return "@「" + m.kind + " " + label + "」"
}

type mentionCatalog struct {
	root     string
	loading  bool
	items    []mention
	loaded   time.Time
	filtered []mention
	filter   string
}

func mentionFiles(root string) []mention {
	var out []mention
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return nil
		}
		if len(out) >= 50000 {
			return fs.SkipAll
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor") {
			return fs.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 || strings.ContainsAny(d.Name(), "\r\n」") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		kind := "文件"
		if d.IsDir() {
			kind = "文件夹"
		}
		out = append(out, mention{kind, filepath.ToSlash(rel), ""})
		return nil
	})
	return out
}

func (s *Shell) mentionChoices(v *wsView, t *taskView, q string) []mention {
	q = strings.ToLower(q)
	var out []mention
	add := func(m mention) {
		if strings.Contains(strings.ToLower(m.kind+" "+m.name+" "+m.ref), q) {
			out = append(out, m)
		}
	}
	for _, ct := range s.bots.contacts {
		if ct.Source == bots.SourceLocalAgent {
			continue
		}
		add(mention{"Bot", ct.Name, ct.Home + "/" + ct.ID})
	}
	if v != nil {
		for _, other := range ordered(v) {
			if other != t {
				add(mention{"任务", clipRunes(taskTitle(other), 48), other.meta.ID})
			}
		}
		root := taskDir(v, t)
		cat := &s.chatTools.files
		if root != "" && !s.isRemote() {
			if cat.root != root {
				*cat = mentionCatalog{root: root}
			}
			if !cat.loading && time.Since(cat.loaded) > 30*time.Second {
				cat.loading = true
				go func() {
					items := mentionFiles(root)
					s.post(func() {
						if cat.root == root {
							cat.items, cat.loading, cat.loaded, cat.filtered = items, false, time.Now(), nil
						}
					})
				}()
			}
			if cat.filtered != nil && cat.filter == q {
				return append(out, cat.filtered...)
			}
			var dirs, files []mention
			for _, m := range cat.items {
				if !strings.Contains(strings.ToLower(m.name), q) && q != m.kind {
					continue
				}
				if m.kind == "文件夹" && len(dirs) < 60 {
					dirs = append(dirs, m)
				} else if m.kind == "文件" && len(files) < 60 {
					files = append(files, m)
				}
				if len(dirs) >= 60 && len(files) >= 60 {
					break
				}
			}
			// Keep both kinds reachable even in large projects.
			cat.filtered = append(append([]mention{}, dirs...), files...)
			cat.filter = q
			out = append(out, cat.filtered...)
		}
	}
	return out
}

// Rune offsets match MyGo's text selection, including paths with spaces.
func mentionAt(text []rune, caret int) (int, string) {
	if caret > len(text) {
		return -1, ""
	}
	for i := caret - 1; i >= 0; i-- {
		switch {
		case text[i] == '@':
			if i > 0 && (unicode.IsLetter(text[i-1]) && text[i-1] < 128 || unicode.IsDigit(text[i-1]) || strings.ContainsRune("._-", text[i-1])) {
				return -1, ""
			}
			return i, string(text[i+1 : caret])
		case unicode.IsSpace(text[i]) || strings.ContainsRune("「」", text[i]):
			return -1, ""
		}
	}
	return -1, ""
}

func mentionSpans(text []rune) [][2]int {
	var spans [][2]int
	start := -1
	for i, r := range text {
		switch {
		case r == '「' && i > 0 && text[i-1] == '@':
			start = i - 1
		case r == '\n':
			start = -1
		case r == '」' && start >= 0:
			kind, _, ok := strings.Cut(string(text[start+2:i]), " ")
			if ok && (kind == "文件夹" || kind == "文件" || kind == "任务" || kind == "Bot") {
				spans = append(spans, [2]int{start, i + 1})
			}
			start = -1
		}
	}
	return spans
}

func (ed *chatEditor) recall(rows []chatLine, draft string, back bool) (string, bool) {
	var history []chatLine
	for _, line := range rows {
		if !line.me || strings.TrimSpace(line.text) == "" {
			continue
		}
		if n := len(history); n > 0 && history[n-1].text == line.text {
			history = history[:n-1]
		}
		history = append(history, line)
	}
	pos := len(history)
	if draft != "" {
		if ed.recalled != draft {
			return "", false
		}
		for i, line := range history {
			if ed.historyID == line.id {
				pos = i
				break
			}
		}
		if pos == len(history) {
			return "", false
		}
	}
	if back {
		pos--
	} else {
		pos++
	}
	if pos < 0 || pos > len(history) {
		return "", false
	}
	if pos == len(history) {
		ed.recalled, ed.historyID = "", ""
		return "", true
	}
	ed.recalled, ed.historyID = history[pos].text, history[pos].id
	return ed.recalled, true
}

type editorHook func(*ui.Context, *palette, ui.Element, *string) func(ui.TextKey) bool

func (s *Shell) taskEditor(v *wsView, t *taskView) editorHook {
	ed := &v.editor
	if t != nil {
		ed = &t.chat.editor
	}
	return s.chatEditor(v, t, ed, func() []chatLine {
		if t == nil {
			return nil
		}
		return taskLines(t)
	})
}

func (s *Shell) chatEditor(v *wsView, t *taskView, ed *chatEditor, lines func() []chatLine) editorHook {
	return func(c *ui.Context, pal *palette, area ui.Element, input *string) func(ui.TextKey) bool {
		ed.focused = area.Focused()
		text := *input
		if text != ed.recalled {
			ed.historyID, ed.recalled = "", ""
		}
		if ed.setCaret {
			area.SetTextSelection(ed.caret, ed.caret)
			ed.setCaret = false
		}
		s.spellArea(c, pal, area, input, ed)
		a, b := area.TextSelection()
		rs := []rune(text)
		spans := mentionSpans(rs)
		if len(spans) > 0 {
			ui.ScrollHorizontal(c).Height(composerCtlH).Children(func() {
				ui.Row(c).Gap(4).Children(func() {
					for _, sp := range spans {
						lo, hi := sp[0], sp[1]
						area.TextRanges(ui.TextRange{Start: lo, End: hi, Color: c.Theme().Accent, Weight: 600})
						label := string(rs[lo+2 : hi-1])
						if smallButton(c, btnSecondary, clipRunes(label, 28)+" ×").Key(lo).Tooltip(tx("移除提及：") + label).Clicked() {
							setDraft(input, string(rs[:lo])+string(rs[hi:]))
						}
					}
				})
			})
		}
		start, q := mentionAt(rs, b)
		if text != ed.dismissed {
			ed.dismissed = ""
		}
		var matches []mention
		if a == b && start >= 0 && text != ed.dismissed {
			matches = s.mentionChoices(v, t, q)
		}
		if ed.query != q || ed.selected >= len(matches) {
			ed.query, ed.selected = q, 0
		}
		insert := func(m mention) string {
			prefix := string(rs[:start]) + m.token() + " "
			ed.caret, ed.setCaret = utf8.RuneCountInString(prefix), true
			return prefix + string(rs[b:])
		}
		loading := v != nil && !s.isRemote() && a == b && start >= 0 && ed.dismissed != text && s.chatTools.files.loading
		if loading {
			ui.Text(c, tx("正在读取文件夹…")).FontSize(12).TextColor(pal.subtle)
		}
		if len(matches) > 0 {
			ui.Column(c).Key("mentions").MaxHeight(148).Children(func() {
				ui.Scroll(c).Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						for i, m := range matches {
							r := ui.Row(c).Key(i).Gap(8).AlignItems(ui.Center).Padding(4, 8).Radius(radM).Cursor(ui.CursorPointer).Label(tx("提及 ") + m.name)
							if i == ed.selected || r.Hovered() {
								r.Background(pal.hover)
							}
							if i == ed.selected && ed.reveal {
								r.ScrollIntoView()
								ed.reveal = false
							}
							r.Children(func() {
								tag(c, pal, tx(m.kind)) // the token itself stays as the runtime reads it
								ui.Text(c, m.name).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).FontSize(13).Tooltip(m.token())
							})
							if r.Clicked() {
								setDraft(input, insert(m))
							}
						}
					})
				})
			})
		}
		return func(k ui.TextKey) bool {
			if k.Mods != 0 || k.Text() != text {
				return false
			}
			if n := len(matches); n > 0 {
				switch k.Key {
				case ui.KeyEscape:
					ed.dismissed = text
				case ui.KeyDown:
					ed.selected, ed.reveal = (ed.selected+1)%n, true
				case ui.KeyUp:
					ed.selected, ed.reveal = (ed.selected+n-1)%n, true
				case ui.KeyEnter, ui.KeyTab:
					k.SetText(insert(matches[ed.selected]))
				default:
					return false
				}
				return true
			}
			if loading && k.Key == ui.KeyEnter {
				return true
			}
			if a != b || b > len(rs) {
				return false
			}
			if k.Key == ui.KeyBackspace {
				for _, sp := range spans {
					if b == sp[1] {
						k.SetText(string(rs[:sp[0]]) + string(rs[b:]))
						ed.caret, ed.setCaret = sp[0], true
						return true
					}
				}
			}
			back := k.Key == ui.KeyUp
			if !back && k.Key != ui.KeyDown {
				return false
			}
			if back && strings.Contains(string(rs[:b]), "\n") || !back && strings.Contains(string(rs[b:]), "\n") {
				return false
			}
			if next, ok := ed.recall(lines(), text, back); ok {
				k.SetText(next)
				return true
			}
			return false
		}
	}
}
