package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

func tx(source string) string                      { return i18n.T(source) }
func txn(source string, n int, args ...any) string { return i18n.N(source, n, args...) }

// LoadLanguage runs before the first window and before notification hooks.
func (s *Shell) LoadLanguage(root string) {
	if err := i18n.Load(root); err != nil {
		s.notice = tx("无法读取语言设置：") + describe(err)
	}
	s.Lang = i18n.Language()
}

func (s *Shell) languageRow(c *ui.Context, pal *palette) {
	label := tx("界面语言")
	prefRow(c, pal, label, "", func() {
		codes := []string{i18n.System, "zh", "en"}
		names := []string{tx("跟随系统"), "简体中文", "English"}
		pick := names[0]
		for i, code := range codes {
			if i18n.Preference() == code {
				pick = names[i]
			}
		}
		if ui.Select(c, &pick, names).Label(label).Width(260).Changed() {
			for i, name := range names {
				if pick == name {
					if err := i18n.Save(s.App.Layout.Root, codes[i]); err != nil {
						s.notice = tx("无法保存语言设置：") + describe(err)
						return
					}
					s.Lang = i18n.Language()
					s.prefs.codePick = ""
					return
				}
			}
		}
	})
}

// Keep the canonical protocol name in the credential draft, including when
// the language changes while the user is filling in the form.
func languageSelect(c *ui.Context, value *string, options []string, disabled bool) {
	labels := make([]string, len(options))
	for i, opt := range options {
		labels[i] = tx(opt)
	}
	pick := tx(*value)
	if ui.Select(c, &pick, labels).Width(260).Disabled(disabled).Changed() {
		for i, label := range labels {
			if label == pick {
				*value = options[i]
				return
			}
		}
	}
}

// Approval outcomes remain stable for command history and outsideWrites.
func (d decision) answerLabel() string {
	if d.choice == "允许" {
		return tx("已允许")
	}
	return tx("已拒绝")
}
func (d decision) expandLabel() string {
	if d.choice == "允许" {
		return tx("展开你允许的内容")
	}
	return tx("展开你拒绝的内容")
}
func (d decision) answerText() string {
	if rest, ok := strings.CutPrefix(d.text, "你允许了："); ok {
		return tx("你允许了：") + rest
	}
	if rest, ok := strings.CutPrefix(d.text, "你拒绝了："); ok {
		return tx("你拒绝了：") + rest
	}
	return d.text
}
