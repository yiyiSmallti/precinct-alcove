package shell

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/keybindings"
)

type chord struct {
	mods ui.Modifiers
	key  ui.Key
}

var keyNames = func() map[ui.Key]string {
	names := map[ui.Key]string{
		ui.KeyEnter: "Enter", ui.KeySpace: "Space", ui.KeyTab: "Tab", ui.KeyBackspace: "Backspace", ui.KeyDelete: "Delete", ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
		ui.KeyLeft: "Left", ui.KeyRight: "Right", ui.KeyUp: "Up", ui.KeyDown: "Down",
		ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
	}
	for i := range 26 {
		names[ui.KeyA+ui.Key(i)] = string('A' + rune(i))
	}
	for i := range 10 {
		names[ui.Key0+ui.Key(i)] = string('0' + rune(i))
	}
	for i := range 12 {
		names[ui.KeyF1+ui.Key(i)] = fmt.Sprintf("F%d", i+1)
	}
	return names
}()

func (k chord) validate() error {
	if k.isDoubleTap() && slices.Contains([]ui.Modifiers{ui.Shift, ui.Alt, ui.Cmd, ui.Ctrl}, k.mods) {
		return nil
	}
	if keyNames[k.key] == "" || k.mods & ^(ui.Shift|ui.Alt|ui.Cmd|ui.Ctrl) != 0 {
		return fmt.Errorf("%s", tx("不支持这个按键"))
	}
	if k.mods & ^ui.Shift == 0 && (k.key < ui.KeyF1 || k.key > ui.KeyF12) {
		mods := tx("Ctrl 或 Alt")
		if ui.Cmd == ui.Super {
			mods = tx("⌘、⌃ 或 ⌥")
		}
		return fmt.Errorf(tx("请同时按住 %s，或使用 F1 至 F12"), mods)
	}
	if k.mods & ^ui.Shift == ui.Alt && k.key == ui.KeyF4 {
		return fmt.Errorf("%s", tx("Alt+F4 用于关闭窗口，请换一个组合键"))
	}
	if k.mods == ui.Cmd && slices.Contains([]ui.Key{ui.KeyS, ui.KeyC, ui.KeyX, ui.KeyV, ui.KeyA, ui.KeyQ, ui.KeyW}, k.key) {
		return fmt.Errorf("%s", tx("该组合键已用于编辑、搜索或窗口操作"))
	}
	if k.takenByInput() {
		return fmt.Errorf("%s", tx("该组合键在输入框中会先被文本编辑使用"))
	}
	return nil
}

// takenByInput reports keys mygo text inputs take before window shortcuts, so
// a recorded chord must not promise to work while the cursor is in a field.
func (k chord) takenByInput() bool {
	m := k.mods & ^ui.Shift
	switch k.key {
	case ui.KeyBackspace, ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd, ui.KeyDelete,
		ui.KeyUp, ui.KeyDown, ui.KeyPageUp, ui.KeyPageDown:
		return true
	}
	if m == ui.Cmd && slices.Contains([]ui.Key{ui.KeyA, ui.KeyC, ui.KeyX, ui.KeyV, ui.KeyY}, k.key) {
		return true
	}
	if ui.Cmd == ui.Super && m == ui.Ctrl && slices.Contains([]ui.Key{ui.KeyA, ui.KeyB, ui.KeyD, ui.KeyE, ui.KeyF, ui.KeyH, ui.KeyK, ui.KeyN, ui.KeyP}, k.key) {
		return true
	}
	if ui.Cmd == ui.Super && m == ui.Alt {
		switch k.key {
		case ui.KeyEnter, ui.KeyTab, ui.KeyEscape:
			return false
		}
		if k.key >= ui.KeyF1 && k.key <= ui.KeyF12 {
			return false
		}
		return keyNames[k.key] != ""
	}
	return false
}

func parseModifier(name string) ui.Modifiers {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mod", "cmd", "command":
		return ui.Cmd
	case "ctrl", "control":
		return ui.Ctrl
	case "alt", "option":
		return ui.Alt
	case "shift":
		return ui.Shift
	}
	return 0
}

func parseChord(str string) (chord, error) {
	var k chord
	parts := strings.Split(str, "+")
	if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "DoubleTap") {
		if k = doubleTap(parseModifier(parts[1])); k.mods == 0 {
			return chord{}, fmt.Errorf(tx("无效的修饰键 %q"), parts[1])
		}
		return k, nil
	}
	for _, part := range parts[:len(parts)-1] {
		mod := parseModifier(part)
		if mod == 0 || k.mods&mod != 0 {
			return chord{}, fmt.Errorf(tx("无效的修饰键 %q"), part)
		}
		k.mods |= mod
	}
	for key, n := range keyNames {
		if strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), n) {
			k.key = key
			break
		}
	}
	if k.key == ui.KeyUnknown {
		return chord{}, fmt.Errorf("%s", tx("不支持这个按键"))
	}
	return k, k.validate()
}

// Mod travels between Command on macOS and Control on Windows.
func (k chord) format(display bool) string {
	var parts []string
	mac := display && runtime.GOOS == "darwin"
	add := func(mod ui.Modifiers, word, symbol string) {
		if k.mods&mod != 0 {
			if mac {
				word = symbol
			}
			parts = append(parts, word)
		}
	}
	if ui.Cmd != ui.Ctrl {
		add(ui.Ctrl, "Ctrl", "⌃")
	}
	if !mac {
		name := "Mod"
		if display {
			name = "Ctrl"
		}
		add(ui.Cmd, name, "")
	}
	add(ui.Alt, "Alt", "⌥")
	add(ui.Shift, "Shift", "⇧")
	if mac {
		add(ui.Cmd, "", "⌘")
	}
	if k.isDoubleTap() {
		if display {
			return fmt.Sprintf(tx("双击 %s"), parts[0])
		}
		return "DoubleTap+" + parts[0]
	}
	key, sep := keyNames[k.key], "+"
	if display && k.key == ui.KeyEnter {
		key = "↵"
	}
	if mac {
		sep = ""
	}
	return strings.Join(append(parts, key), sep)
}

type shortcutDef struct {
	id, title  string
	defaultKey chord
	run        func(*Shell)
}

// Keep delivery, the settings list and the palette hints on one set of IDs.
// Approval and undo only claim their keys while the action exists.
var windowShortcuts = []shortcutDef{
	{"palette", "命令面板", chord{ui.Cmd, ui.KeyK}, (*Shell).openPalette},
	{"new", "新任务", chord{ui.Cmd, ui.KeyN}, func(s *Shell) { s.newTaskHere() }},
	{"waiting", "看板 · 待处理", chord{ui.Cmd, ui.Key1}, (*Shell).showWaiting},
	{"tasks", "看板 · 任务", chord{ui.Cmd, ui.Key2}, func(s *Shell) { s.page = PageTasks }},
	{"find", "看板 · 搜索任务", chord{ui.Cmd, ui.KeyF}, (*Shell).focusBoardSearch},
	{"settings", "设置", chord{ui.Cmd, ui.KeyComma}, func(s *Shell) { s.page = PageSettings }},
	{"previous", "上一个任务", chord{ui.Cmd | ui.Shift, ui.KeyBracketLeft}, func(s *Shell) { s.stepTask(-1) }},
	{"next", "下一个任务", chord{ui.Cmd | ui.Shift, ui.KeyBracketRight}, func(s *Shell) { s.stepTask(1) }},
	{"answer", "允许一次或提交回答", chord{ui.Cmd, ui.KeyEnter}, (*Shell).answerTarget},
	{"undo", "撤销移除", chord{ui.Cmd, ui.KeyZ}, (*Shell).undoNow},
	{"tree", "切换文件树", chord{ui.Cmd | ui.Shift, ui.KeyF}, (*Shell).toggleTree},
	{"changes", "切换改动", chord{ui.Cmd | ui.Shift, ui.KeyD}, toggleSide(tabChanges)},
	{"browser", "切换浏览器", chord{ui.Cmd | ui.Shift, ui.KeyB}, toggleSide(tabBrowser)},
	{"terminal", "切换终端", chord{ui.Cmd, ui.KeyJ}, toggleSide(tabTerminal)},
	{"background", "切换后台任务", chord{ui.Cmd | ui.Shift, ui.KeyK}, toggleSide(tabBackground)},
	{"git-history", "Git 历史", chord{ui.Cmd | ui.Shift, ui.KeyG}, (*Shell).toggleGitHistory},
}

func (s *Shell) focusBoardSearch() {
	if s.page == PageTasks {
		s.boardFocus = true
	}
}

func toggleSide(kind tabKind) func(*Shell) {
	return func(s *Shell) {
		if v := s.pageView(); v != nil && s.page == pageWS+v.ws.ID {
			s.openKind(v, v.tasks[v.current], kind)
		}
	}
}

type shortcutState struct {
	file           *keybindings.File
	overrides      map[string][]chord
	query, problem string
	fileProblem    string // unreadable entries still in the file
	failed         string // the command problem is about, "" for the whole file
	filter         int    // shortcutFilters
	recorder       *shortcutRecorder
	system         systemKeys
}

// parse rereads the loaded file's entries, so a save of one command keeps
// the warnings for any other entry still wrong in the file.
func (st *shortcutState) parse() {
	st.overrides = make(map[string][]chord)
	var problems []string
	for _, d := range windowShortcuts {
		vals, err := st.file.Get(d.id)
		if vals == nil && err == nil {
			continue
		}
		st.overrides[d.id] = []chord{}
		for _, v := range vals {
			var key chord
			key, err = parseChord(v)
			if err != nil {
				break
			}
			if !slices.Contains(st.overrides[d.id], key) {
				st.overrides[d.id] = append(st.overrides[d.id], key)
			}
		}
		if err != nil {
			// A line that can't be read leaves the command on its default.
			delete(st.overrides, d.id)
			problems = append(problems, tx(d.title)+"："+err.Error()+tx("，暂用默认按键"))
		}
	}
	st.fileProblem = strings.Join(problems, "\n")
}

func (s *Shell) loadShortcuts() {
	if s.App == nil {
		return
	}
	st := shortcutState{overrides: make(map[string][]chord), query: s.keys.query, filter: s.keys.filter,
		system: systemKeys{taken: s.keys.system.taken, busy: s.keys.system.busy}}
	defer func() { s.keys = st }()
	file, err := keybindings.Load(s.App.Layout.Root)
	if err != nil {
		st.problem, st.fileProblem = tx(err.Error()), tx(err.Error())
		return
	}
	st.file = file
	st.parse()
	st.problem = st.fileProblem
}

func (st *shortcutState) bindings(d shortcutDef) []chord {
	if val, ok := st.overrides[d.id]; ok {
		return val
	}
	return []chord{d.defaultKey}
}

func (st *shortcutState) conflict(id string, k chord) string {
	for _, other := range windowShortcuts {
		if id != other.id && slices.Contains(st.bindings(other), k) {
			return fmt.Sprintf(tx("%s 与「%s」冲突"), k.format(true), tx(other.title))
		}
	}
	return ""
}

func (st *shortcutState) save(d shortcutDef, keys []chord) error {
	if st.file == nil {
		return fmt.Errorf("%s", tx("无法读取快捷键文件，请重新加载"))
	}
	var vals []string
	if keys != nil {
		vals = []string{}
		for _, k := range keys {
			if err := k.validate(); err != nil {
				return err
			}
			vals = append(vals, k.format(false))
		}
	}
	if keys == nil || slices.Equal(keys, []chord{d.defaultKey}) {
		keys = nil
		vals = nil
		if st.file.Shared(d.id) {
			// Without an entry here the one for every system would apply.
			vals = []string{d.defaultKey.format(false)}
		}
	}
	check := keys
	if keys == nil {
		check = []chord{d.defaultKey}
	}
	for _, k := range check {
		if msg := st.conflict(d.id, k); msg != "" {
			return fmt.Errorf("%s", msg)
		}
	}
	if err := st.file.Set(d.id, vals); err != nil {
		return err
	}
	st.parse()
	st.problem, st.failed = st.fileProblem, ""
	return nil
}

// shortcutDefs is filled in init so shortcut lookup does not tie the table's
// initializer to the window code it names.
var shortcutDefs []shortcutDef

func init() {
	shortcutDefs = windowShortcuts
}

func shortcutByID(id string) (shortcutDef, bool) {
	for _, d := range shortcutDefs {
		if d.id == id {
			return d, true
		}
	}
	return shortcutDef{}, false
}

func (s *Shell) shortcutHint(id string) string {
	if d, ok := shortcutByID(id); ok {
		if keys := s.keys.bindings(d); len(keys) > 0 {
			return keys[0].format(true)
		}
	}
	return ""
}

func (s *Shell) shortcutTip(label, id string) string {
	if hint := s.shortcutHint(id); hint != "" {
		return label + "（" + hint + "）"
	}
	return label
}

func (s *Shell) shortcuts(c *ui.Context) {
	s.syncTaps()
	tapped := s.taps.hit
	s.taps.hit = 0
	if s.keys.recorder != nil {
		return
	}
	// While words are being dictated, Escape is the dictation's (voiceFrame).
	if s.page == PageSettings && !s.voiceState().Phase.Active() && c.Shortcut(0, ui.KeyEscape) {
		s.leaveSettings()
		s.focusPage()
		return
	}
	for _, d := range windowShortcuts {
		if d.id == "answer" && s.slipTarget == nil || d.id == "undo" && s.pendingUndo == nil || d.id == "find" && s.page != PageTasks {
			continue
		}
		for _, k := range s.keys.bindings(d) {
			pressed := k.mods == tapped
			if !k.isDoubleTap() {
				pressed = c.Shortcut(k.mods, k.key)
			}
			if pressed && s.keys.conflict(d.id, k) == "" {
				d.run(s)
				return
			}
		}
	}
	if s.deskShortcut(c) || s.fileShortcuts(c) {
		return
	}
	s.extensionShortcut(c)
}

// focusPage gives the keyboard to the box of the task or new-task page shown.
func (s *Shell) focusPage() {
	id, ok := strings.CutPrefix(s.page, pageWS)
	if !ok {
		return
	}
	if v := s.view(id); v != nil {
		focusInput = &v.draft
		if tk := v.tasks[v.current]; tk != nil {
			focusInput = &tk.input
		}
	}
}
