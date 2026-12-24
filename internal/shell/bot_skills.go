package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// Both entry points edit the same per-bot draft. No global skill switches
// are changed, and closing the dialog discards all uncommitted choices.
type botSkillView struct {
	standalone    bool
	query         string
	filter        int
	preview, text string
}

func (d *botDialog) selectedSkills() map[string]bool {
	selected := make(map[string]bool)
	for _, entry := range d.page.Editor.Skills {
		if name, ok := bots.SkillName(entry); ok {
			selected[name] = true
		}
	}
	return selected
}

func (d *botDialog) skillFilters(c *ui.Context, pal *palette) {
	st := &d.skills
	chosen := d.selectedSkills()
	total := 0
	for _, sk := range d.page.SkillOptions {
		if sk.Enabled || chosen[sk.Name] {
			total++
		}
	}
	selected := len(chosen)
	ui.Column(c).Padding(0, 20, 12).Gap(8).Children(func() {
		botHint(c, tx("选中的技能说明会随对话发给此 Bot，不影响其他 Bot 或全局技能设置。"))
		if skipped := d.page.SkippedSkills(); len(skipped) != 0 {
			msg := fmt.Sprintf(tx("记忆和技能说明超过 64 KB，以下技能不会自动加载：%s"), strings.Join(skipped, "、"))
			ui.Text(c, clipText(msg, 120)).Tooltip(msg).FontSize(12).TextColor(c.Theme().Danger)
		}
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			q := st.query
			ui.SearchField(c.Key("bot-skills-search"), &st.query).Label(tx("搜索技能")).Placeholder(tx("搜索技能")).MinWidth(140).Grow(1)
			if q != st.query {
				d.scroll = ui.ScrollState{}
			}
			segmentTrack(c, pal, "bot-skills-filter", func() {
				for i, item := range []struct {
					label string
					count int
				}{
					{tx("全部"), total}, {tx("已选"), selected}, {tx("未选"), total - selected},
				} {
					if segment(c, pal, i, item.label, fmt.Sprintf("%s %d", item.label, item.count), st.filter == i) {
						st.filter = i
						d.scroll = ui.ScrollState{}
					}
				}
			})
		})
	})
}

func (s *Shell) botSkillList(c *ui.Context, pal *palette, d *botDialog) {
	st := &d.skills
	if len(d.page.SkillOptions) == 0 {
		botHint(c, tx("暂无技能，可在技能页添加个人技能。"))
		return
	}
	selected := d.selectedSkills()
	q := strings.ToLower(strings.TrimSpace(st.query))
	shown := 0
	for _, sk := range d.page.SkillOptions {
		on := selected[sk.Name]
		if (st.filter == 1 && !on) || (st.filter == 2 && on) || (!sk.Enabled && !on) {
			continue
		}
		scope := tx("Bot 自带")
		if !sk.Enabled {
			scope = tx("不可用")
		} else if sk.Scope != app.SkillBot {
			scope = s.skillScope(sk)
		}
		about := skillAbout(sk.Name, sk.Description)
		if q != "" && !strings.Contains(strings.ToLower(strings.Join([]string{sk.Name, sk.Title, about, scope, sk.Plugin}, " ")), q) {
			continue
		}
		shown++
		cardBox(c, pal, cardPlain).Key("bot-skill:" + sk.Name).Padding(12).Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, sk.Name).FontSize(13).FontWeight(600).Tooltip(sk.Name)
						tag(c, pal, scope)
					})
					if sk.Enabled {
						botHint(c, clipText(about, 110))
					} else {
						ui.Text(c, tx("技能已停用或文件不可用，可移除此选择。")).FontSize(12).TextColor(c.Theme().Danger)
					}
				})
				if sk.Enabled {
					label := tx("查看说明")
					if st.preview == sk.Name {
						label = tx("收起说明")
					}
					if smallButton(c, btnGhost, label).Label(label + " " + sk.Name).Clicked() {
						if st.preview == sk.Name {
							st.preview, st.text = "", ""
						} else {
							s.botOperation(d, func() (func(), error) {
								text, err := s.App.SkillFileText(sk.Dir, "SKILL.md")
								return func() { st.preview, st.text = sk.Name, text }, err
							})
						}
					}
				}
				label, _ := skillSwitchText(on, sk.Name)
				next := on
				toggle(c.Key("select:"+sk.Name), &next).Label(label)
				if next != on {
					d.page.SetSkill(sk.Name, next)
				}
			})
			if st.preview == sk.Name && sk.Enabled {
				ui.Box(c).Height(1).Background(pal.hairline)
				s.skillMarkdown(c, pal, st.text)
			}
		})
	}
	if shown == 0 {
		botHint(c, tx("未找到匹配项"))
	}
}
