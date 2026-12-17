package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func (s *Shell) extensionEditor(owner, path string) *pkg.CustomEditor {
	var result *pkg.CustomEditor
	best := 0
	for _, r := range s.extensionsFor(owner) {
		for i := range r.Contributes.Editors {
			v := &r.Contributes.Editors[i]
			if n := v.Score(path); v.Entry == "" && n > best {
				result, best = v, n
			}
		}
	}
	return result
}

func (s *Shell) extensionLanguage(owner, path string) *editor.Language {
	var result *pkg.Syntax
	best := 0
	for _, r := range s.extensionsFor(owner) {
		for i := range r.Contributes.Syntaxes {
			v := &r.Contributes.Syntaxes[i]
			if n := v.Score(path); n > best {
				result, best = v, n
			}
		}
	}
	if result == nil {
		return editor.LanguageFor(path)
	}
	keywords := map[string]bool{}
	for _, word := range result.Keywords {
		keywords[word] = true
	}
	comment := result.LineComment
	return &editor.Language{Name: result.Title, LineComment: comment, Tokenizer: editor.TokenizerFunc(func(line string, _ uint64, out []editor.Token) ([]editor.Token, uint64) {
		base := len(out)
		for i := 0; i < len(line); {
			if comment != "" && strings.HasPrefix(line[i:], comment) {
				out = append(out, editor.Token{Kind: editor.TokenComment, End: len(line)})
				break
			}
			start := i
			kind := editor.TokenText
			r, n := utf8.DecodeRuneInString(line[i:])
			i += n
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				for i < len(line) {
					next, size := utf8.DecodeRuneInString(line[i:])
					if !unicode.IsLetter(next) && !unicode.IsDigit(next) && next != '_' {
						break
					}
					i += size
				}
				if keywords[line[start:i]] {
					kind = editor.TokenKeyword
				} else if unicode.IsDigit(r) {
					kind = editor.TokenNumber
				}
			}
			if len(out) > base && out[len(out)-1].Kind == kind {
				out[len(out)-1].End = i
			} else {
				out = append(out, editor.Token{Kind: kind, End: i})
			}
		}
		return out, 0
	})}
}

// Preview rendering is entirely native. Plugins never receive the path
// or any file bytes. The ordinary editor controls write access and conflicts.
type extensionPreview struct {
	mode, text string
	loaded     bool
}

const (
	maxPreviewText  = 1 << 20
	maxPreviewLines = 20000
)

// indentFits works out, without writing it, that json.Indent's output for
// data stays within the preview's limits.
func indentFits(data []byte) bool {
	size, lines, depth := len(data), 0, 0
	inString, escaped := false, false
	for _, b := range data {
		switch {
		case escaped:
			escaped = false
			continue
		case inString:
			escaped = b == '\\'
			inString = b != '"'
			continue
		}
		switch b {
		case '"':
			inString = true
			continue
		case '{', '[':
			depth++
		case '}', ']':
			depth = max(depth-1, 0)
		case ',':
		default:
			continue
		}
		lines++
		size += 2 + 2*depth
		if size > maxPreviewText || lines > maxPreviewLines {
			return false
		}
	}
	return true
}

func renderExtensionFile(path, mode string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if err != nil {
		return "", err
	}
	if len(data) > 256<<10 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("仅支持 256 KiB 以内的 UTF-8 文本")
	}
	if bytes.Count(data, []byte("\n")) > maxPreviewLines {
		return "", fmt.Errorf("超过 %d 行，请用原预览查看", maxPreviewLines)
	}
	var out bytes.Buffer
	switch mode {
	case "json":
		// Indenting repeats the depth on every line: a small nested file
		// could become gigabytes. Such a file is shown as it is.
		if !indentFits(data) {
			if !json.Valid(data) {
				return "", errors.New("不是有效的 JSON")
			}
			return tx("层级太深或内容太多，未重新排版：\n\n") + string(data), nil
		}
		if err = json.Indent(&out, data, "", "  "); err != nil {
			return "", err
		}
	case "lines":
		for i, line := range strings.Split(string(data), "\n") {
			fmt.Fprintf(&out, "%4d   %s\n", i+1, line)
		}
	case "checklist":
		done, total := 0, 0
		for _, line := range strings.Split(string(data), "\n") {
			text := strings.TrimSpace(line)
			text = strings.TrimPrefix(text, "- ")
			switch {
			case strings.HasPrefix(strings.ToLower(text), "[x]"):
				done++
				total++
			case strings.HasPrefix(text, "[ ]"):
				total++
			}
		}
		fmt.Fprintf(&out, tx("已完成 %d / %d\n\n%s"), done, total, data)
	}
	return out.String(), nil
}

// extensionPreviewEditor is the extension whose preview stands in for fp's
// page, nil when the page itself shows.
func (s *Shell) extensionPreviewEditor(v *wsView, fp *filePreviewState) *pkg.CustomEditor {
	if fp.plugin || fp.original || fp.meta.Size > 256<<10 {
		return nil
	}
	switch fp.meta.Kind {
	case filepreview.KindCode, filepreview.KindJSON, filepreview.KindMarkdown, filepreview.KindCSV:
		return s.extensionEditor(v.ws.OwnerName(), fp.path)
	default:
		return nil
	}
}

func (s *Shell) extensionPreviewBody(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState) bool {
	ed := s.extensionPreviewEditor(v, fp)
	if ed == nil {
		return false
	}
	if fp.custom == nil || fp.custom.mode != ed.Preview {
		state := &extensionPreview{mode: ed.Preview}
		fp.custom = state
		path := fp.path
		go func() {
			text, err := renderExtensionFile(path, state.mode)
			if err != nil {
				text = tx("预览失败：") + describe(err)
			}
			s.post(func() { state.text, state.loaded = text, true })
		}()
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(12).Gap(8).Children(func() {
			heading(c, ed.Title, headingCard)
			if !fp.custom.loaded {
				ui.Spinner(c)
			} else {
				ui.Text(c, fp.custom.text).Font(pal.mono).Selectable()
			}
		})
	})
	return true
}

func (s *Shell) extensionEditorBar(c *ui.Context, v *wsView, fp *filePreviewState) {
	if fp.edit == nil || fp.edit.web != nil {
		return
	}
	if ed := s.extensionEditor(v.ws.OwnerName(), fp.path); ed != nil {
		ui.Row(c).Padding(4, 12).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, ed.Title).FontSize(12).TextColor(c.Theme().TextMuted)
			for _, snippet := range ed.Snippets {
				if smallButton(c, btnSecondary, snippet.Title).Clicked() {
					fp.edit.st.Insert(snippet.Text)
					fp.edit.autofocus = true
				}
			}
		})
	}
}

func (s *Shell) toggleExtensionPreview(c *ui.Context, v *wsView, fp *filePreviewState) {
	if fp.plugin || fp.starting || fp.meta.Size > 256<<10 || s.extensionEditor(v.ws.OwnerName(), fp.path) == nil {
		return
	}
	switch fp.meta.Kind {
	case filepreview.KindCode, filepreview.KindJSON, filepreview.KindMarkdown, filepreview.KindCSV:
	default:
		return
	}
	label := tx("原预览")
	if fp.original {
		label = tx("插件预览")
	}
	if smallButton(c, btnGhost, label).Clicked() {
		fp.original = !fp.original
	}
}
