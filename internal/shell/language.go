package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

func tx(source string) string                      { return i18n.T(source) }
func txAs(source, sense string) string             { return i18n.As(source, sense) }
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
		names := []string{tx("跟随系统"), "简体中文", "English (preview)"}
		pick := names[0]
		for i, code := range codes {
			if i18n.Preference() == code {
				pick = names[i]
			}
		}
		if ui.Select(c, &pick, names).Label(label).Width(260).MaxWidthPercent(100).Changed() {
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
	if ui.Select(c, &pick, labels).Width(260).MaxWidthPercent(100).Disabled(disabled).Changed() {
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

// terminalStartup is why a session waits while its program is not ready.
const terminalStartup = "%s 还没准备好：可能要先登录，或确认信任这个文件夹、Alcove 的 hooks。请在终端里完成，完成后切回对话。"

// terminalWhy is a session's wait in the UI language. The reason itself stays
// in the source language: paired devices read it, and startup compares it.
func terminalWhy(why string) string {
	before, after, _ := strings.Cut(terminalStartup, "%s")
	if program, ok := strings.CutSuffix(why, after); ok && before == "" {
		return fmt.Sprintf(tx(terminalStartup), program)
	}
	return tx(why)
}

// txOnly translates s only when it is one of the given phrases Alcove itself
// writes, so a title a person chose is never taken for one of ours.
func txOnly(s string, ours ...string) string {
	if slices.Contains(ours, s) {
		return tx(s)
	}
	return s
}
