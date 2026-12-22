package pkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/language"
)

// Contributions are data. Only an installed plugin can forward a command
// to its own registered sidecar UI. No manifest string is a shell command.
type Contributions struct {
	Commands    []Command      `json:"commands,omitempty"`
	Keybindings []Binding      `json:"keybindings,omitempty"`
	Panels      []Panel        `json:"panels,omitempty"`
	Pages       []WebPage      `json:"pages,omitempty"`
	Status      []StatusItem   `json:"statusBarItems,omitempty"`
	Themes      []Theme        `json:"themes,omitempty"`
	Icons       []IconTheme    `json:"iconThemes,omitempty"`
	Fonts       []Font         `json:"fonts,omitempty"`
	Languages   []LanguagePack `json:"languagePacks,omitempty"`
	Syntaxes    []Syntax       `json:"syntaxes,omitempty"`
	Editors     []CustomEditor `json:"customEditors,omitempty"`
	Hooks       []Hook         `json:"hooks,omitempty"`
}

func (c *Contributions) UnmarshalJSON(data []byte) error {
	type plain Contributions
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(c))
}

type Named struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}
type Command struct {
	Named
	When   string `json:"when,omitempty"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text,omitempty"`
}
type Binding struct {
	Command string `json:"command"`
	Key     string `json:"key"`
	When    string `json:"when,omitempty"`
}
type Panel struct {
	Named
	Items []PanelItem `json:"items"`
}

// WebPage is a page of the plugin's own in the window: an .html file of the
// package, shown in an isolated web view with an entry among the window's pages.
type WebPage struct {
	Named
	Entry string `json:"entry"`
	Icon  string `json:"icon,omitempty"`
}

// PageIcons are the names a page's icon goes by.
var PageIcons = []string{"puzzle", "chat", "inbox", "cloud", "folder", "file", "terminal", "gear"}

// maxPages bounds the web pages of one plugin.
const maxPages = 8

type PanelItem struct {
	Text    string `json:"text"`
	Command string `json:"command,omitempty"`
}
type StatusItem struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Command string `json:"command,omitempty"`
	Tooltip string `json:"tooltip,omitempty"`
}
type Theme struct {
	Named
	Mode   string `json:"mode"`
	Accent string `json:"accent"`
}
type IconTheme struct {
	Named
	Icons map[string]string `json:"icons"`
}
type Font struct {
	Family string `json:"family"`
	Path   string `json:"path,omitempty"`
}
type LanguagePack struct {
	Locale      string            `json:"locale"`
	DisplayName string            `json:"displayName"`
	Strings     map[string]string `json:"strings"`
}
type FileMatch struct {
	Extensions []string `json:"extensions,omitempty"`
	Filenames  []string `json:"filenames,omitempty"`
}
type Syntax struct {
	Named
	FileMatch
	Keywords    []string `json:"keywords"`
	LineComment string   `json:"lineComment,omitempty"`
}
type CustomEditor struct {
	Named
	FileMatch
	Preview  string    `json:"preview,omitempty"`
	Snippets []Snippet `json:"snippets,omitempty"`
	// Entry is the editor's own page (an .html file of the package), shown
	// in an isolated web view; ContentKind is what it edits: text or bytes.
	Entry       string `json:"entry,omitempty"`
	ContentKind string `json:"contentKind,omitempty"`
}
type Snippet struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}
type Hook struct {
	Event   string `json:"event"`
	Command string `json:"command,omitempty"`
	// OnError is what a failing deciding hook does: pass (the default)
	// goes on without it, deny refuses the action.
	OnError string `json:"onError,omitempty"`
}

// Score prefers exact names over suffixes, then the longest suffix.
func (m FileMatch) Score(file string) int {
	base := strings.ToLower(filepath.Base(file))
	for _, f := range m.Filenames {
		if strings.EqualFold(f, base) {
			return len(base) + 1
		}
	}
	best := 0
	for _, e := range m.Extensions {
		if strings.HasSuffix(base, strings.ToLower(e)) {
			best = max(best, len(e))
		}
	}
	return best
}

var idPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)
var accentPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Restrict bindings to modified letters; never consume editing shortcuts.
var chordPattern = regexp.MustCompile(`^Mod\+(Shift\+|Alt\+|Alt\+Shift\+)[A-Z]$`)

func labelOK(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 256 && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func (c *Contributions) Check(sidecar bool, files map[string]bool) error {
	if c == nil {
		return nil
	}
	seen := map[string]bool{}
	claim := func(k, id string) bool {
		key := k + ":" + strings.ToLower(id)
		if seen[key] || !idPattern.MatchString(id) || len(seen) >= 128 {
			return false
		}
		seen[key] = true
		return true
	}
	named := func(k string, n Named) bool { return labelOK(n.Title) && claim(k, n.ID) }
	cmds := map[string]Command{}
	scope := func(w string) string {
		if w == "" {
			return "global"
		}
		return w
	}
	for _, v := range c.Commands {
		if !named("command", v.Named) || !slices.Contains([]string{"global", "workspace"}, scope(v.When)) {
			return fmt.Errorf("命令无效或重复：%s", v.ID)
		}
		cmds[v.ID] = v
	}
	keys := map[string]bool{}
	for _, v := range c.Keybindings {
		cmd, ok := cmds[v.Command]
		if !ok || scope(cmd.When) != scope(v.When) || !chordPattern.MatchString(v.Key) || keys[v.Key] || slices.Contains([]string{"Mod+Shift+F", "Mod+Shift+G", "Mod+Shift+D", "Mod+Shift+B", "Mod+Shift+K", "Mod+Shift+Z"}, v.Key) {
			return fmt.Errorf("快捷键无效、冲突或范围不匹配：%s", v.Key)
		}
		keys[v.Key] = true
	}
	panels, status := map[string]bool{}, map[string]bool{}
	for _, v := range c.Panels {
		if !named("panel", v.Named) || len(v.Items) == 0 || len(v.Items) > 64 {
			return fmt.Errorf("面板无效：%s", v.ID)
		}
		panels[v.ID] = true
		for _, item := range v.Items {
			if strings.TrimSpace(item.Text) == "" || len(item.Text) > 4096 || item.Command != "" && (cmds[item.Command].ID == "" || !labelOK(item.Text)) {
				return fmt.Errorf("面板内容或命令无效：%s", v.ID)
			}
		}
	}
	pages := map[string]bool{}
	for _, v := range c.Pages {
		if !named("page", v.Named) || len(c.Pages) > maxPages || v.Icon != "" && !slices.Contains(PageIcons, v.Icon) {
			return fmt.Errorf("网页无效：%s", v.ID)
		}
		if !pageFile(v.Entry, files) {
			return fmt.Errorf("网页的入口必须是包内的 .html 文件：%s", v.Entry)
		}
		pages[v.ID] = true
	}
	for _, v := range c.Status {
		if !claim("status", v.ID) || !labelOK(v.Text) || len(v.Tooltip) > 512 || v.Command != "" && cmds[v.Command].ID == "" || len(c.Status) > 8 {
			return fmt.Errorf("状态栏项无效：%s", v.ID)
		}
		status[v.ID] = true
	}
	for _, v := range c.Commands {
		valid := false
		switch v.Action {
		case "panel.open":
			valid = panels[v.Target]
		case "page.open":
			valid = pages[v.Target]
		case "status.update":
			valid = status[v.Target] && labelOK(v.Text)
		case "message":
			valid = labelOK(v.Text)
		case "ui.action":
			valid = sidecar && idPattern.MatchString(v.Target)
		case "settings.open", "tasks.open", "plugins.open", "task.new":
			valid = true
		}
		if !valid {
			return fmt.Errorf("命令动作或目标无效：%s", v.ID)
		}
	}
	for _, v := range c.Hooks {
		cmd, ok := cmds[v.Command], claim("hook", v.Event)
		if v.Command == "" {
			point, known := HookPoints[v.Event]
			ok = ok && known && sidecar && (v.OnError == "" || point.Decides && slices.Contains([]string{"pass", "deny"}, v.OnError))
		} else {
			ok = ok && v.OnError == "" && slices.Contains(observedEvents, v.Event) && slices.Contains([]string{"message", "status.update", "ui.action"}, cmd.Action) && scope(cmd.When) == "global"
		}
		if !ok {
			return fmt.Errorf("事件或处理方式无效：%s", v.Event)
		}
	}
	for _, v := range c.Themes {
		if !named("theme", v.Named) || !accentPattern.MatchString(v.Accent) || !slices.Contains([]string{"light", "dark", ""}, v.Mode) {
			return fmt.Errorf("主题无效：%s", v.ID)
		}
	}
	for _, v := range c.Icons {
		if !named("icons", v.Named) || len(v.Icons) == 0 || len(v.Icons) > 128 {
			return fmt.Errorf("图标主题无效：%s", v.ID)
		}
		for ext, key := range v.Icons {
			if !validExtension(ext) || !slices.Contains([]string{"code", "text", "data", "config", "style", "web", "media", "archive", "pdf"}, key) {
				return fmt.Errorf("图标映射无效：%s", ext)
			}
		}
	}
	for _, v := range c.Fonts {
		key := "font:" + strings.ToLower(v.Family)
		if seen[key] || !labelOK(v.Family) || len(c.Fonts) > 8 || v.Path != "" && (!safeRel(v.Path) || !files[v.Path] || !slices.Contains([]string{".otf", ".ttf"}, strings.ToLower(filepath.Ext(v.Path)))) {
			return fmt.Errorf("字体或文件无效：%s", v.Family)
		}
		seen[key] = true
	}
	for _, v := range c.Languages {
		if _, err := language.Parse(v.Locale); err != nil || !claim("locale", v.Locale) || !labelOK(v.DisplayName) || len(v.Strings) == 0 {
			return fmt.Errorf("语言包无效：%s", v.Locale)
		}
		for k, value := range v.Strings {
			if !slices.Contains([]string{"plugins", "tasks", "settings", "waiting", "skills", "automations", "newTask", "edit", "done"}, k) || !labelOK(value) {
				return fmt.Errorf("不能翻译此项：%s", k)
			}
		}
	}
	for _, v := range c.Syntaxes {
		if !named("syntax", v.Named) || !v.valid() || len(v.Keywords) == 0 || len(v.Keywords) > 512 || len(v.LineComment) > 16 {
			return fmt.Errorf("语法无效：%s", v.ID)
		}
		for _, k := range v.Keywords {
			if !labelOK(k) || strings.ContainsFunc(k, unicode.IsSpace) {
				return fmt.Errorf("关键字无效：%s", k)
			}
		}
	}
	for _, v := range c.Editors {
		if !named("editor", v.Named) || !v.valid() || len(v.Snippets) > 16 {
			return fmt.Errorf("编辑器无效：%s", v.ID)
		}
		if v.Entry != "" {
			if v.Preview != "" || len(v.Snippets) > 0 || !slices.Contains([]string{"", "text", "bytes"}, v.ContentKind) {
				return fmt.Errorf("网页编辑器只能声明 entry 和 contentKind：%s", v.ID)
			}
			if !pageFile(v.Entry, files) {
				return fmt.Errorf("网页编辑器的入口必须是包内的 .html 文件：%s", v.Entry)
			}
		} else if v.ContentKind != "" || !slices.Contains([]string{"lines", "json", "checklist"}, v.Preview) {
			return fmt.Errorf("编辑器无效：%s", v.ID)
		}
		for _, item := range v.Snippets {
			if !labelOK(item.Title) || item.Text == "" || len(item.Text) > 4096 {
				return fmt.Errorf("编辑器片段无效：%s", v.ID)
			}
		}
	}
	return nil
}

// pageFile reports whether entry is an .html file of the package.
func pageFile(entry string, files map[string]bool) bool {
	return safeRel(entry) && !strings.Contains(entry, `\`) && path.Clean(entry) == entry && files[entry] && strings.ToLower(path.Ext(entry)) == ".html"
}

func validExtension(s string) bool {
	return len(s) > 1 && len(s) <= 64 && s[0] == '.' && pkgSuffix.MatchString(s[1:])
}

var pkgSuffix = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*$`)

func (m FileMatch) valid() bool {
	n := len(m.Extensions) + len(m.Filenames)
	if n == 0 || n > 64 {
		return false
	}
	for _, s := range m.Extensions {
		if !validExtension(s) {
			return false
		}
	}
	for _, s := range m.Filenames {
		if !ValidSegment(s) || !labelOK(s) {
			return false
		}
	}
	return true
}

// ReviewKey is what the user agreed to: everything that acts, is shown in a
// new place or is given files. Wording and colours reload freely, as does
// new text in a panel already agreed to.
func (c *Contributions) ReviewKey() string {
	if c == nil {
		c = &Contributions{}
	}
	var places [][]string
	for _, p := range c.Panels {
		places = append(places, []string{"panel", p.ID})
	}
	for _, p := range c.Pages {
		places = append(places, []string{"page", p.ID, p.Entry})
	}
	for _, v := range c.Status {
		places = append(places, []string{"status", v.ID, v.Command})
	}
	for _, e := range c.Editors {
		files := append(slices.Clone(e.Extensions), e.Filenames...)
		slices.Sort(files)
		places = append(places, append([]string{"editor", e.ID, e.Entry, e.ContentKind}, files...))
	}
	slices.SortFunc(places, slices.Compare)
	b, _ := json.Marshal([]any{append([]Binding{}, c.Keybindings...), append([]Hook{}, c.Hooks...), append([]Command{}, c.Commands...), places})
	return string(b)
}
