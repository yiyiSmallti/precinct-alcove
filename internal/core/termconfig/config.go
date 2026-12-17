// Package termconfig stores device-local terminal preferences. Projects only
// scope commands; opening an untrusted repository cannot install commands.
package termconfig

import (
	"encoding/json"
	"errors"
	"fmt"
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
	return Config{Size: 14, Height: 1, Cursor: "block", Blink: true, Rows: 5000, Colors: Colors{}, Themes: map[string]Colors{}}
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
	return p, nil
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
