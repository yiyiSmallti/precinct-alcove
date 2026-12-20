// Package termconfig stores device-local terminal preferences. Projects only
// scope commands; opening an untrusted repository cannot install commands.
package termconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type Config struct {
	Font             string
	Size, Height     float32
	Cursor           string
	Blink, Copy, Alt bool
	// AltSide limits Alt to the "left" or the "right" Option key; "" is both.
	AltSide  string
	Rows     int
	Shell    string
	Theme    string
	Colors   Colors
	Themes   map[string]Colors
	Commands []Command

	// What Default sets applies to a file written before a field was.
	Weight     int // 100 to 900
	Ligatures  bool
	PadX, PadY float32
	Scroll     float32 // multiplies the wheel and the touchpad
	Contrast   float32 // WCAG ratio, 1 leaves colors alone
	// CursorOpacity and InactiveOpacity are shares of 1; the second is of a
	// terminal in a split that is not the active one.
	CursorOpacity, InactiveOpacity float32

	RightPaste     bool // a secondary click pastes
	HoverFocus     bool
	HideMouse      bool // while typing
	ClipboardWrite bool // programs may write the clipboard (OSC 52)
	TrimCopy       bool // drop the indent all copied lines share
	ConfirmClose   bool
	ScopeHistory   bool // one shell history per folder

	root string
}

type Colors map[string]string

type Command struct {
	ID, Project, Label, Text, Agent string
	Enter                           bool
}

func (q Command) Visible(project string) bool { return q.Project == "" || q.Project == project }
func (q Command) Validate() error {
	if strings.TrimSpace(q.Label) == "" || strings.TrimSpace(q.Text) == "" {
		return errors.New("请填写名称和内容")
	}
	for _, r := range q.Text {
		if unicode.IsControl(r) && r != '\r' && r != '\n' && (q.Agent == "" || r != '\t') {
			return errors.New("内容不能包含控制字符")
		}
	}
	return nil
}

func (q Command) Input(cmd bool) string {
	text := q.Text
	if strings.ContainsAny(text, "\r\n") {
		var lines []string
		for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
			if s := strings.TrimSpace(line); s != "" {
				lines = append(lines, s)
			}
		}
		sep := "; "
		if cmd {
			sep = " & "
		}
		text = strings.Join(lines, sep)
	}
	if q.Enter {
		text += "\r"
	}
	return text
}

func Default() Config {
	return Config{Size: 14, Height: 1, Cursor: "block", Blink: true, Rows: 5000, Colors: Colors{}, Themes: map[string]Colors{},
		Weight: 400, Ligatures: true, PadX: 6, PadY: 4, Scroll: 1, Contrast: 1, CursorOpacity: 1, InactiveOpacity: 1, ClipboardWrite: true}
}

func (p Config) Validate() error {
	if !(p.Size >= 6 && p.Size <= 96) {
		return errors.New("字号范围为 6 至 96")
	}
	if !(p.Height >= 1 && p.Height <= 3) {
		return errors.New("行高范围为 1 至 3")
	}
	if p.Rows < 1000 || p.Rows > 50000 {
		return errors.New("回滚行数范围为 1000 至 50000")
	}
	switch p.Cursor {
	case "block", "bar", "underline":
	default:
		return errors.New("未知光标样式")
	}
	switch p.AltSide {
	case "", "left", "right":
	default:
		return errors.New("未知 Option 键设置")
	}
	if p.Weight < 100 || p.Weight > 900 {
		return errors.New("字重范围为 100 至 900")
	}
	if !(p.PadX >= 0 && p.PadX <= 64 && p.PadY >= 0 && p.PadY <= 64) {
		return errors.New("内边距范围为 0 至 64")
	}
	if !(p.Scroll >= 0.25 && p.Scroll <= 5) {
		return errors.New("滚动速度范围为 0.25 至 5 倍")
	}
	if !(p.Contrast >= 1 && p.Contrast <= 21) {
		return errors.New("对比度范围为 1 至 21")
	}
	if !(p.CursorOpacity >= 0 && p.CursorOpacity <= 1 && p.InactiveOpacity >= 0.1 && p.InactiveOpacity <= 1) {
		return errors.New("不透明度超出范围")
	}
	for _, v := range p.Colors {
		if Hex(v) == "" {
			return errors.New("颜色请使用 #RRGGBB 格式")
		}
	}
	return nil
}

// MyGo budgets scrollback in bytes. Estimate a row at 120 cells plus
// metadata, keeping memory bounded even with a large requested history.
func (p Config) Scrollback() int { return min(50000, max(1000, p.Rows)) * 1024 }

func Read(root string) (Config, error) {
	p := Default()
	err := fsutil.ReadJSON(filepath.Join(root, "terminal.json"), &p)
	if err == nil {
		err = p.Validate()
	}
	if err != nil {
		return Default(), err
	}
	if p.Colors == nil {
		p.Colors = Colors{}
	}
	if p.Themes == nil {
		p.Themes = map[string]Colors{}
	}
	p.root = root
	return p, nil
}

// Clone is p sharing nothing with it that may be changed in place.
func (p Config) Clone() Config {
	p.Colors, p.Themes = maps.Clone(p.Colors), maps.Clone(p.Themes)
	return p
}

// HistoryDir is the folder that keeps the shell history of the terminals
// opened in dir, made when missing; "" keeps the shell's own.
func (p Config) HistoryDir(dir string) string {
	if !p.ScopeHistory || p.root == "" || dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	folder, err := filepath.Abs(filepath.Join(p.root, "terminal-history", hex.EncodeToString(sum[:8])))
	if err != nil || os.MkdirAll(folder, 0o700) != nil {
		return ""
	}
	return folder
}

// TrimIndent drops the spaces every line of text that is not blank begins
// with: the margin an agent draws its output behind.
func TrimIndent(text string) string {
	lines := strings.Split(text, "\n")
	indent := -1
	for _, line := range lines {
		if rest := strings.TrimLeft(line, " "); rest != "" && rest != "\r" && (indent < 0 || len(line)-len(rest) < indent) {
			indent = len(line) - len(rest)
		}
	}
	if indent <= 0 {
		return text
	}
	for i, line := range lines {
		lines[i] = line[min(indent, len(line)-len(strings.TrimLeft(line, " "))):]
	}
	return strings.Join(lines, "\n")
}

// Keep future fields on the file and on surviving command records.
func (p Config) Save(root string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if root == "" {
		return errors.New("找不到数据目录")
	}
	path := filepath.Join(root, "terminal.json")
	before, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		return fsutil.WriteJSON(path, p, 0600)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(before, &fields); err != nil || fields == nil {
		return errors.New("终端配置文件损坏，已保留原文件")
	}
	var prev []map[string]json.RawMessage
	if raw := fields["Commands"]; raw != nil {
		if err = json.Unmarshal(raw, &prev); err != nil {
			return err
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var commands []map[string]json.RawMessage
	if err = json.Unmarshal(fields["Commands"], &commands); err != nil {
		return err
	}
	byID := map[string]map[string]json.RawMessage{}
	for _, q := range prev {
		byID[string(q["ID"])] = q
	}
	for _, q := range commands {
		for k, v := range byID[string(q["ID"])] {
			if _, exists := q[k]; !exists {
				q[k] = v
			}
		}
	}
	if fields["Commands"], err = json.Marshal(commands); err != nil {
		return err
	}
	if err = fsutil.WriteFile(path+".bak", before, 0600); err != nil {
		return fmt.Errorf("备份终端设置失败：%w", err)
	}
	return fsutil.WriteJSON(path, fields, 0600)
}
