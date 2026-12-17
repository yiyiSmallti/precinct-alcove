package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

var editorDelayOptions = []struct {
	label string
	ms    int
}{
	{"500 ms", 500},
	{"1 秒", 1000},
	{"2 秒", 2000},
	{"5 秒", 5000},
}

var editorTabSizeOptions = []struct {
	label string
	size  int
}{
	{"自动", 0},
	{"2", 2},
	{"4", 4},
	{"8", 8},
}

var editorFontSizeOptions = []struct {
	label string
	size  int
}{
	{"默认", 0},
	{"12", 12},
	{"13", 13},
	{"14", 14},
	{"16", 16},
}

// editorSettings renders the collapsible 编辑器 settings section in 通用.
func (s *Shell) editorSettings(c *ui.Context, pal *palette) {
	ed := s.settings.Editor
	summary := editorSettingsSummary(ed)

	s.collapsibleGroup(c, pal, "other:editor", "编辑器", summary, false, func() {
		prefRow(c, pal, "自动保存", "停止输入片刻后自动保存到磁盘（存在外部修改冲突时暂停）", func() {
			on := ed.AutoSave
			if toggle(c, &on).Label("自动保存").Changed() {
				ed.AutoSave = on
				s.saveEditorSettings(ed)
			}
		})
		if ed.AutoSave {
			prefRow(c, pal, "自动保存延迟", "最后一次输入后等待多久自动保存", func() {
				cur := -1 // a pause set by hand in the file
				delayMs := int(ed.EffectiveAutoSaveDelay().Milliseconds())
				for i, opt := range editorDelayOptions {
					if delayMs == opt.ms {
						cur = i
						break
					}
				}
				labels := make([]string, len(editorDelayOptions))
				for i, opt := range editorDelayOptions {
					labels[i] = opt.label
				}
				if segmentPick(c, pal, "editor-autosave-delay", "自动保存延迟", &cur, labels...) {
					ed.AutoSaveDelayMs = editorDelayOptions[cur].ms
					s.saveEditorSettings(ed)
				}
			})
		}

		prefRow(c, pal, "保存时格式化", "保存前使用本机格式化工具（gofmt、prettier、biome、ruff 等）", func() {
			on := ed.FormatOnSave
			if toggle(c, &on).Label("保存时格式化").Changed() {
				ed.FormatOnSave = on
				s.saveEditorSettings(ed)
			}
		})
		if ed.FormatOnSave {
			prefRow(c, pal, "自定义格式化命令", "留空按文件类型自动选择；从标准输入读原文、在标准输出写结果，{file} 是当前文件", func() {
				if s.formatDraft == nil {
					cmd := ed.FormatCommand
					s.formatDraft = &cmd
				}
				in := textField(c.Key("editor-format-cmd"), pal, s.formatDraft, btnM, true).
					Grow(1).MinWidth(0).
					Placeholder("例如：prettier --stdin-filepath {file}")
				changed := *s.formatDraft != ed.FormatCommand
				if (usableButton(c, btnSecondary, "保存命令", changed).Clicked() || in.Submitted()) && changed {
					ed.FormatCommand = *s.formatDraft
					s.formatDraft = nil
					s.saveEditorSettings(ed)
				}
			})
		}

		prefRow(c, pal, "缩进方式", "按 Tab 键插入空格或制表符", func() {
			cur := 0
			switch ed.EffectiveIndentStyle() {
			case "spaces":
				cur = 1
			case "tabs":
				cur = 2
			}
			if segmentPick(c, pal, "editor-indent-style", "缩进方式", &cur, "自动", "空格", "制表符") {
				switch cur {
				case 1:
					ed.IndentStyle = "spaces"
				case 2:
					ed.IndentStyle = "tabs"
				default:
					ed.IndentStyle = ""
				}
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "缩进宽度", "每级缩进占用的列数", func() {
			cur := 0
			ts := ed.EffectiveTabSize()
			for i, opt := range editorTabSizeOptions {
				if opt.size == ts {
					cur = i
					break
				}
			}
			labels := make([]string, len(editorTabSizeOptions))
			for i, opt := range editorTabSizeOptions {
				labels[i] = opt.label
			}
			if segmentPick(c, pal, "editor-tab-size", "缩进宽度", &cur, labels...) {
				ed.TabSize = editorTabSizeOptions[cur].size
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "自动换行", "超出编辑区宽度时自动折行显示", func() {
			cur := 0
			if ed.EffectiveWordWrap() {
				cur = 1
			}
			if segmentPick(c, pal, "editor-word-wrap", "自动换行", &cur, "关闭", "开启") {
				if cur == 0 {
					ed.WordWrap = "off"
				} else {
					ed.WordWrap = "on"
				}
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "行尾符", "新建或无换行符文件使用的换行方式；已有换行符的文件保持原样", func() {
			cur := 0
			switch ed.EffectiveEndOfLine() {
			case "lf":
				cur = 1
			case "crlf":
				cur = 2
			}
			if segmentPick(c, pal, "editor-eol", "行尾符", &cur, "自动", "LF", "CRLF") {
				switch cur {
				case 1:
					ed.EndOfLine = "lf"
				case 2:
					ed.EndOfLine = "crlf"
				default:
					ed.EndOfLine = ""
				}
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "末尾补齐换行", "保存非空文本文件时确保以换行符结尾", func() {
			on := ed.InsertFinalNewline
			if toggle(c, &on).Label("末尾补齐换行").Changed() {
				ed.InsertFinalNewline = on
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "编辑器字号", "代码编辑区的字体大小", func() {
			cur := -1
			for i, opt := range editorFontSizeOptions {
				if opt.size == ed.FontSize {
					cur = i
					break
				}
			}
			labels := make([]string, len(editorFontSizeOptions))
			for i, opt := range editorFontSizeOptions {
				labels[i] = opt.label
			}
			if segmentPick(c, pal, "editor-font-size", "编辑器字号", &cur, labels...) {
				ed.FontSize = editorFontSizeOptions[cur].size
				s.saveEditorSettings(ed)
			}
		})

		prefRow(c, pal, "Markdown 并排预览", "编辑 Markdown 文件时默认开启左右并排实时预览", func() {
			on := ed.MarkdownSplit
			if toggle(c, &on).Label("Markdown 并排预览").Changed() {
				ed.MarkdownSplit = on
				s.saveEditorSettings(ed)
			}
		})
	})
}

func editorSettingsSummary(ed app.EditorSettings) string {
	var parts []string
	if ed.AutoSave {
		parts = append(parts, "自动保存")
	}
	if ed.FormatOnSave {
		parts = append(parts, "保存时格式化")
	}
	if ed.EffectiveWordWrap() {
		parts = append(parts, "自动换行")
	} else {
		parts = append(parts, "不换行")
	}
	return strings.Join(parts, " · ")
}

func (s *Shell) saveEditorSettings(ed app.EditorSettings) {
	s.settings.Editor = ed
	s.applyEditorSettingsToOpen()
	s.saveSettings(s.settings)
}

// ownSettings is this computer's settings, also while the window shows
// another device and s.settings are that one's: the files being edited are
// on this computer, and so are the formatters run on them.
func (s *Shell) ownSettings() *app.Settings {
	if s.elsewhere() && s.remote.local != nil {
		return &s.remote.local.settings
	}
	return &s.settings
}

// elsewhere reports whether the window shows another computer.
func (s *Shell) elsewhere() bool { return s.isRemote() && !s.showsHost() }

// applyEditorSettingsToOpen updates all currently open editors with the latest
// editor preferences.
func (s *Shell) applyEditorSettingsToOpen() {
	s.allEdits(func(_ *wsView, fp *filePreviewState) { s.applyEditorPrefs(fp.edit) })
}

// applyEditorPrefs syncs Shell's editor settings onto an editor state unless
// the user explicitly overrode a per-file option in the status bar.
func (s *Shell) applyEditorPrefs(e *fileEdit) {
	if e == nil || e.st == nil {
		return
	}
	own := s.ownSettings()
	ed := own.Editor
	if !e.wrapOverridden {
		e.st.SoftWrap = ed.EffectiveWordWrap() && !e.long
	}
	if !e.indentOverridden {
		e.st.TabSize = ed.EffectiveTabSize()
		switch ed.EffectiveIndentStyle() {
		case "spaces":
			e.st.Indent = editor.IndentSpaces
		case "tabs":
			e.st.Indent = editor.IndentTabs
		default:
			e.st.Indent = editor.IndentAuto
		}
	}
	if sz := ed.EffectiveFontSize(); sz > 0 {
		e.st.Font.Size = sz
	}
	if own.Appearance.CodeFont != "" {
		e.st.Font.Family = own.Appearance.CodeFont
	}
}

// openEditorSettings navigates directly to Settings > 通用 > 编辑器.
func (s *Shell) openEditorSettings() {
	if s.page != PageSettings {
		s.fromSettings = s.page
	}
	s.page = PageSettings
	s.prefs.tab = tabOther
	s.setSectionOpen("other:editor", true)
}

func editorIndentLabel(st *editor.State) string {
	size := st.TabSize
	if size == 0 {
		size = 4
	}
	switch st.Indent {
	case editor.IndentTabs:
		return fmt.Sprintf("制表符: %d", size)
	case editor.IndentSpaces:
		return fmt.Sprintf("空格: %d", size)
	default:
		if st.Buffer != nil && st.Buffer.Language() != nil && st.Buffer.Language().Name == "Go" {
			return fmt.Sprintf("制表符: %d", size)
		}
		return fmt.Sprintf("空格: %d", size)
	}
}
