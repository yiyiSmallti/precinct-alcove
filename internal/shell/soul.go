package shell

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func (s *Shell) agentName() string {
	if s.soul.Name != "" {
		return s.soul.Name
	}
	return personal.DefaultName
}

func (s *Shell) soulSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	raw := s.soul.Raw
	if raw == "" {
		raw = personal.DefaultSoul()
	}
	if s.prefs.soulLoaded != raw {
		s.prefs.soulLoaded = raw
		s.prefs.soulDraft = raw
		s.prefs.soulErr = ""
	}
	dirty := strings.TrimSpace(s.prefs.soulDraft) != strings.TrimSpace(raw)

	settingsGroup(c, pal, "身份与气质（SOUL.md）", func() {
		ui.Column(c).Padding(14, 16).Gap(10).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "当前名字："+s.agentName()).FontSize(13).FontWeight(600)
				if s.soul.Custom {
					tag(c, pal, "已自定义")
				} else {
					tag(c, pal, "内置默认")
				}
			})
			ui.Text(c, "所有个人工作区运行时（旧版运行时、Index、Pi、Codex）启动时都会注入这份 SOUL.md。顶部的 name 字段决定它的名字；组织工作区只会使用名字，不会把自定义正文发往组织网关。修改后从下一次启动的运行时生效。").FontSize(11.5).TextColor(t.TextMuted).LineHeight(1.5)
			s.soulPresetRow(c, pal)
			if ui.TextArea(c, &s.prefs.soulDraft).Label("SOUL.md").Font(pal.mono).FontSize(12.5).Lines(14, 26).Disabled(s.prefs.soulSaving).Changed() {
				s.prefs.soulSaved = false
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				switch {
				case s.prefs.soulErr != "":
					ui.Text(c, s.prefs.soulErr).FontSize(12).TextColor(t.Danger).Grow(1).MinWidth(0)
				case s.prefs.soulSaved && !dirty:
					ui.Text(c, "已保存").FontSize(12).TextColor(pal.done).Grow(1)
				default:
					ui.Spacer(c)
				}
				if s.soul.Custom {
					if usableButton(c, btnSecondary, "恢复默认", !s.prefs.soulSaving).Clicked() {
						s.saveSoul("")
					}
				}
				if dirty {
					if usableButton(c, btnSecondary, "还原修改", !s.prefs.soulSaving).Clicked() {
						s.prefs.soulDraft = raw
						s.prefs.soulErr = ""
					}
				}
				if usableButton(c, btnPrimary, "保存", dirty && !s.prefs.soulSaving).Clicked() {
					s.saveSoul(s.prefs.soulDraft)
				}
			})
		})
	})
}

// soulPresetRow is 从预设开始: a ready-made character fills the editor
// (the 人设与风格 presets of the daily assistant, Charter ADR 0010); nothing
// is saved until 保存. The learned habits and a name of the user's own stay.
func (s *Shell) soulPresetRow(c *ui.Context, pal *palette) {
	t := c.Theme()
	labels := make([]string, len(personal.Presets))
	for i, p := range personal.Presets {
		labels[i] = p.Name + " · " + p.Label
	}
	if s.prefs.soulPreset == "" {
		s.prefs.soulPreset = labels[0]
	}
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Select(c, &s.prefs.soulPreset, labels).Label("从预设开始").Width(240)
			if usableButton(c, btnSecondary, "用这个开始", !s.prefs.soulSaving).Clicked() {
				for i, l := range labels {
					if l != s.prefs.soulPreset {
						continue
					}
					text, err := personal.FromPreset(personal.Presets[i].ID, s.prefs.soulDraft)
					if err != nil {
						s.prefs.soulErr = describe(err)
						break
					}
					s.prefs.soulDraft, s.prefs.soulErr, s.prefs.soulSaved = text, "", false
				}
			}
		})
		for i, p := range personal.Presets {
			if labels[i] == s.prefs.soulPreset {
				ui.Text(c, p.Blurb+"。换上后正文整篇替换，学到的说话习惯和你自己起的名字保留，点保存才生效。").FontSize(11.5).TextColor(t.TextMuted).LineHeight(1.5)
			}
		}
	})
}

func (s *Shell) saveSoul(text string) {
	if s.App == nil {
		return
	}
	s.prefs.soulSaving = true
	s.prefs.soulErr = ""
	s.prefs.soulSaved = false
	go func() {
		var err error
		var soul personal.Soul
		if s.isRemote() {
			if rc := s.remote.activeClient; rc != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err = rc.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: text}, nil)
				cancel()
				if err == nil {
					soul = personal.Soul{Raw: text}
				}
			}
		} else {
			err = s.App.Personal.SetSoul(text)
			soul, _ = s.App.Personal.Soul()
		}
		s.post(func() {
			s.prefs.soulSaving = false
			if err != nil {
				s.prefs.soulErr = describe(err)
				return
			}
			s.soul = soul
			s.prefs.soulLoaded = soul.Raw
			s.prefs.soulDraft = soul.Raw
			s.prefs.soulSaved = true
			if s.isRemote() {
				s.refreshActiveRemote()
			}
		})
	}()
}
