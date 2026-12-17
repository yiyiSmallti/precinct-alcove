package termconfig

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

func Hex(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = strings.Repeat(s[:1], 2) + strings.Repeat(s[1:2], 2) + strings.Repeat(s[2:], 2)
	}
	if len(s) != 6 {
		return ""
	}
	if _, err := hex.DecodeString(s); err != nil {
		return ""
	}
	return "#" + strings.ToLower(s)
}

// Import only reads the selected file. Never follow includes or evaluate
// directives (a terminal config may itself contain executable commands).
func Import(p Config, source, path string) (Config, error) {
	st, err := os.Stat(path)
	if err != nil {
		return p, err
	}
	if !st.Mode().IsRegular() {
		return p, errors.New("请选择普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	const limit = 1 << 20
	st, err = f.Stat()
	if err != nil {
		return p, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return p, errors.New("请选择不超过 1 MiB 的配置文件")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return p, err
	}
	if len(b) > limit {
		return p, errors.New("配置文件太大")
	}
	return parse(p, source, filepath.Base(path), strings.TrimPrefix(string(b), "\ufeff"))
}

var kittyContinuation = regexp.MustCompile(`\r?\n[ \t]*\\`)
var familySpec = regexp.MustCompile(`(?:^|\s)family=("[^"]+"|'[^']+'|\S+)`)

func parse(p Config, source, name, data string) (Config, error) {
	p.Colors = maps.Clone(p.Colors)
	p.Themes = maps.Clone(p.Themes)
	if source == "Warp" {
		return warp(p, name, data)
	}
	kitty := source == "Kitty"
	fileColors := Colors{}
	hasANSI, hasTheme := false, false
	if kitty {
		data = kittyContinuation.ReplaceAllString(data, "")
	}
	count := 0
	fontSet := false
	for line := range strings.SplitSeq(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if kitty {
			i := strings.IndexAny(line, " \t")
			if i < 1 {
				continue
			}
			k, v = line[:i], line[i:]
			k = strings.ReplaceAll(k, "_", "-")
		} else if !ok {
			v = "true"
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[0] == v[len(v)-1] {
			v = v[1 : len(v)-1]
		}
		switch k {
		case "theme":
			if kitty || v == "" || strings.ContainsAny(v, "/\\") {
				continue
			}
			p.Theme = v
			hasTheme = true
		case "font-family":
			if !kitty && v == "" {
				fontSet = false
				continue
			}
			if !kitty && fontSet {
				continue
			}
			if kitty && strings.Contains(v, "=") {
				m := familySpec.FindStringSubmatch(v)
				if m == nil {
					continue
				}
				v = strings.Trim(m[1], "\"'")
			}
			if v == "" || v == "auto" || v == "monospace" {
				continue
			}
			p.Font = v
			fontSet = true
		case "font-size":
			n, _ := strconv.ParseFloat(v, 32)
			if !(n >= 6 && n <= 96) {
				continue
			}
			p.Size = float32(n)
		case "adjust-cell-height":
			if !strings.HasSuffix(v, "%") {
				continue
			}
			n, e := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 32)
			if e != nil || !(n >= 0 && n <= 200) {
				continue
			}
			p.Height = 1 + float32(n)/100
		case "scrollback-lines":
			n, e := strconv.Atoi(v)
			if e != nil || n < 1000 || n > 50000 {
				continue
			}
			p.Rows = n
		case "cursor-style", "cursor-shape":
			if v == "beam" {
				v = "bar"
			}
			if v != "block" && v != "bar" && v != "underline" {
				continue
			}
			p.Cursor = v
		case "cursor-blink-interval":
			interval, _, _ := strings.Cut(v, " ")
			n, e := strconv.ParseFloat(interval, 32)
			if e != nil {
				continue
			}
			p.Blink = n != 0
		case "cursor-style-blink", "macos-option-as-alt", "copy-on-select":
			var on bool
			side := strings.ToLower(v)
			if k == "macos-option-as-alt" && (side == "left" || side == "right") {
				p.Alt, p.AltSide = true, side
				break
			}
			switch side {
			case "yes", "true", "on", "both", "y", "1", "t", "clipboard":
				on = true
			case "false", "off", "no", "n", "none", "0", "f":
			default:
				continue
			}
			switch k {
			case "cursor-style-blink":
				p.Blink = on
			case "macos-option-as-alt":
				p.Alt, p.AltSide = on, ""
			default:
				p.Copy = on
			}
		default:
			switch k {
			case "cursor":
				k = "cursor-color"
			case "cursor-text-color":
				k = "cursor-text"
			case "foreground", "background", "cursor-color", "cursor-text", "selection-background", "selection-foreground", "search-background", "search-foreground", "search-selected-background", "search-selected-foreground":
			case "palette":
				idx, col, found := strings.Cut(v, "=")
				if !found {
					continue
				}
				idx = strings.TrimSpace(idx)
				base := 10
				if len(idx) > 2 && strings.ContainsAny(idx, "xXoObB") {
					base = 0
				}
				n, e := strconv.ParseInt(idx, base, 32)
				if e != nil || n < 0 || n > 15 {
					continue
				}
				k = "color" + strconv.Itoa(int(n))
				v = strings.TrimSpace(col)
			default:
				if !kitty || !strings.HasPrefix(k, "color") {
					continue
				}
				n, e := strconv.Atoi(k[5:])
				if e != nil || n < 0 || n > 15 {
					continue
				}
				k = "color" + strconv.Itoa(n)
			}
			if i := strings.IndexAny(v, " \t"); i >= 0 {
				v = v[:i]
			}
			col := Hex(v)
			if col == "" {
				continue
			}
			fileColors[k] = col
			hasANSI = hasANSI || strings.HasPrefix(k, "color")
		}
		count++
	}
	if count == 0 {
		return p, errors.New("没有识别到可导入的终端设置")
	}
	if !hasTheme && hasANSI && fileColors["background"] != "" && fileColors["foreground"] != "" {
		return customTheme(p, source+" · "+strings.TrimSuffix(name, filepath.Ext(name)), fileColors), nil
	}
	maps.Copy(p.Colors, fileColors)
	return p, nil
}

func warpColor(value any) string {
	switch x := value.(type) {
	case string:
		return Hex(x)
	case map[string]any:
		for _, key := range []string{"top", "bottom", "left", "right"} {
			if s, ok := x[key].(string); ok && Hex(s) != "" {
				return Hex(s)
			}
		}
	}
	return ""
}

func warp(p Config, file, data string) (Config, error) {
	var y struct {
		Name                                   string
		Background, Foreground, Cursor, Accent any
		Palette                                map[string]map[string]string `yaml:"terminal_colors"`
	}
	if err := yaml.Unmarshal([]byte(data), &y); err != nil {
		return p, fmt.Errorf("Warp 主题解析失败：%w", err)
	}
	colors := Colors{}
	for group, key := range []string{"normal", "bright"} {
		for i, name := range []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"} {
			if col := Hex(y.Palette[key][name]); col != "" {
				colors["color"+strconv.Itoa(group*8+i)] = col
			}
		}
	}
	if len(colors) == 0 || warpColor(y.Background) == "" || warpColor(y.Foreground) == "" {
		return p, errors.New("Warp 主题需要背景、前景和至少一种 ANSI 颜色")
	}
	colors["foreground"], colors["background"] = warpColor(y.Foreground), warpColor(y.Background)
	cursor := warpColor(y.Cursor)
	if cursor == "" {
		cursor = warpColor(y.Accent)
	}
	if cursor != "" {
		colors["cursor-color"] = cursor
	}
	name := strings.TrimSpace(y.Name)
	if name == "" {
		name = strings.TrimSuffix(file, filepath.Ext(file))
	}
	return customTheme(p, "Warp · "+name, colors), nil
}

func customTheme(p Config, base string, colors Colors) Config {
	p.Theme = base
	for i := 2; p.Themes[p.Theme] != nil; i++ {
		p.Theme = fmt.Sprintf("%s (%d)", base, i)
	}
	p.Themes[p.Theme] = colors
	p.Colors = Colors{}
	return p
}
