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
	settingsGroup(c, pal, tx("身份与气质"), func() {
		s.soulRows(c, pal)
	})
}

func (s *Shell) soulRows(c *ui.Context, pal *palette) {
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

	ui.Column(c).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("当前名字：")+s.agentName()).FontSize(13).FontWeight(600)
			if s.soul.Custom {
				tag(c, pal, tx("已自定义"))
			} else {
				tag(c, pal, tx("内置默认"))
			}
		})
		s.soulPresetRow(c, pal)
		if areaField(c, pal, &s.prefs.soulDraft, btnM, !s.prefs.soulSaving).Label("SOUL.md").Font(pal.mono).Lines(10, 22).Changed() {
			s.prefs.soulSaved = false
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case s.prefs.soulErr != "":
				ui.Text(c, s.prefs.soulErr).FontSize(12).TextColor(t.Danger).Grow(1).MinWidth(0)
			case s.prefs.soulSaved && !dirty:
				ui.Text(c, tx("已保存")).FontSize(12).TextColor(pal.done).Grow(1)
			default:
				ui.Spacer(c)
			}
			if s.soul.Custom {
				if usableButton(c, btnSecondary, tx("恢复默认"), !s.prefs.soulSaving).Clicked() {
					s.askDefaultSoul(raw, dirty)
				}
			}
			if dirty {
				if usableButton(c, btnSecondary, tx("还原修改"), !s.prefs.soulSaving).Clicked() {
					s.prefs.soulDraft = raw
					s.prefs.soulErr = ""
				}
			}
			if usableButton(c, btnPrimary, tx("保存"), dirty && !s.prefs.soulSaving).Clicked() {
				s.saveSoul(s.prefs.soulDraft)
			}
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
	shown := make([]string, len(personal.Presets))
	for i, p := range personal.Presets {
		shown[i] = p.Name + " · " + tx(p.Label)
	}
	if s.prefs.soulPreset == "" {
		s.prefs.soulPreset = labels[0]
	}
	pick := s.prefs.soulPreset
	for i, l := range labels {
		if l == s.prefs.soulPreset {
			pick = shown[i]
		}
	}
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Select(c, &pick, shown).Label(tx("从预设开始")).Width(240).Changed() {
				for i, l := range shown {
					if l == pick {
						s.prefs.soulPreset = labels[i]
					}
				}
			}
			if usableButton(c, btnSecondary, tx("用这个开始"), !s.prefs.soulSaving).Clicked() {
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
				ui.Text(c, tx(p.Blurb)).FontSize(11.5).TextColor(t.TextMuted).LineHeight(1.5)
			}
		}
	})
}

// askDefaultSoul puts the built-in character back. Words the user wrote, saved
// or still in the editor, are gone then, so it asks; the built-in text saved
// as the user's own loses nothing.
func (s *Shell) askDefaultSoul(raw string, dirty bool) {
	run := func() { s.saveSoul("") }
	if !dirty && strings.TrimSpace(raw) == strings.TrimSpace(personal.DefaultSoul()) {
		run()
		return
	}
	s.ask = &askBox{
		title: tx("恢复默认的身份与气质？"),
		body:  tx("你写的内容会丢失。这一步不能撤销。"),
		ok:    tx("恢复默认"),
		run:   run,
	}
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
