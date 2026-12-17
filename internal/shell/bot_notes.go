package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func (s *Shell) noteBody(c *ui.Context, pal *palette, d *botDialog) {
	n := d.page.Notes
	botHint(c, tx("主人保存的记忆 · 随人设提供给当前 Bot，历史仅保留最近 50 次修改。"))
	areaField(c, pal, &d.note, btnM, true).Lines(2, 6).Label(tx("记忆内容")).Placeholder(tx("希望这个 Bot 记住什么？"))
	save := tx("添加记忆")
	if d.edit != 0 {
		save = tx("保存修改")
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if button(c, btnPrimary, save).Clicked() {
			act := "添加"
			if d.edit != 0 {
				act = "编辑"
			}
			s.changeNote(d, act, d.edit)
		}
		if d.edit != 0 && smallButton(c, btnGhost, tx("取消编辑")).Clicked() {
			d.note = ""
			d.edit = 0
		}
		if len(n.Entries) > 1 && smallButton(c, btnSecondary, tx("请 Bot 整理")).Tooltip(tx("使用当前模型生成合并建议，确认后才会修改")).Clicked() {
			id := d.page.ID
			s.botOperation(d, func() (func(), error) {
				merge, err := s.App.SuggestNoteMerge(context.Background(), id, n.Revision)
				return func() { d.merge = merge }, err
			})
		}
		dup := n.Tidy()
		if smallButton(c, btnSecondary, tx("合并重复条目")).Clicked() {
			d.confirm = "整理"
		}
		if d.confirm == "整理" {
			botHint(c, txn("保留最早一条，可合并 %d 条重复记忆", len(dup)))
			if len(dup) > 0 && smallButton(c, btnSecondary, tx("确认合并")).Clicked() {
				s.changeNote(d, "整理", 0)
			}
		}
	})
	if len(d.merge.IDs) > 0 {
		cardBox(c, pal, cardPlain).Padding(12).Gap(8).Children(func() {
			botHint(c, tx("以下记忆将合并成一条，确认前可修改建议。"))
			for _, e := range n.Entries {
				if slices.Contains(d.merge.IDs, e.ID) {
					ui.Text(c, "− "+e.Text).FontSize(13)
				}
			}
			areaField(c, pal, &d.merge.Text, btnM, true).Lines(2, 8).Label(tx("合并建议"))
			ui.Row(c).Gap(8).Children(func() {
				if button(c, btnSecondary, tx("保留原文")).Clicked() {
					d.merge = app.NoteMerge{}
				}
				if button(c, btnPrimary, tx("确认采用建议")).Clicked() {
					s.changeNote(d, "合并", 0)
				}
			})
		})
	}
	for _, entry := range n.Entries {
		ui.Row(c).Key(fmt.Sprintf("entry-%d", entry.ID)).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, entry.Text).FontSize(13).MinWidth(0).Grow(1).Selectable()
			if smallButton(c, btnGhost, tx("编辑")).Clicked() {
				d.edit = entry.ID
				d.note = entry.Text
				d.confirm = ""
				d.scroll = ui.ScrollState{}
			}
			if confirmBotChange(c, d, "忘记", entry.ID) {
				s.changeNote(d, "忘记", entry.ID)
			}
		})
	}
	railGroup(c, pal, tx("修改历史"))
	for _, v := range n.History {
		ui.Column(c).Key(fmt.Sprintf("rev-%d", v.Revision)).Gap(4).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				botHint(c, tx(v.Kind)+" · "+v.At.Local().Format(time.DateTime))
				if confirmBotChange(c, d, "撤销", v.Revision) {
					s.changeNote(d, "撤销", v.Revision)
				}
			})
			for _, row := range v.Before {
				botHint(c, "− "+row.Text)
			}
			for _, row := range v.After {
				botHint(c, "+ "+row.Text)
			}
		})
	}
}
func confirmBotChange(c *ui.Context, d *botDialog, act string, id int) bool {
	key := fmt.Sprintf("%s-%d", act, id)
	if d.confirm == key {
		return smallButton(c, btnSecondary, confirmNoteLabel(act)).Clicked()
	}
	if smallButton(c, btnGhost, tx(act)).Clicked() {
		d.confirm = key
	}
	return false
}
func (s *Shell) changeNote(d *botDialog, act string, target int) {
	id, rev, text := d.page.ID, d.page.Notes.Revision, d.note
	if act == "合并" {
		raw, _ := json.Marshal(d.merge)
		text = string(raw)
	}
	s.botOperation(d, func() (func(), error) {
		n, err := s.App.ChangeBotNote(id, rev, act, target, text)
		return func() { d.page.Notes = n; d.merge = app.NoteMerge{}; d.edit = 0; d.note = ""; d.confirm = "" }, err
	})
}
func (s *Shell) patrolBody(c *ui.Context, pal *palette, d *botDialog) {
	p := &d.page.Patrol
	botHint(c, tx("在本机运行期间，按时将这个 Bot 的未完成任务和最近 8 条对话交给所选模型，只读分析并给出建议。会消耗模型用量。"))
	if botToggle(c, pal, "patrol", tx("主动巡视"), p.On) {
		p.On = !p.On
	}
	if p.On {
		if botToggle(c, pal, "weekdays", tx("仅工作日"), p.Weekdays) {
			p.Weekdays = !p.Weekdays
		}
		for i, label := range []string{"每 4 小时 · 8 至 20 点", "每 2 小时 · 8 至 20 点", "每天 8 点和 13 点", "每天早上 8 点"} {
			if botToggle(c, pal, "period-"+label, tx(label), p.Every == i) {
				p.Every = i
			}
		}
		areaField(c, pal, &p.Focus, btnM, true).Lines(2, 6).Label(tx("巡视重点")).Placeholder(tx("希望它特别关注什么？"))
		s.patrolSources(c, pal, d)
	}
	if button(c, btnPrimary, tx("保存巡视设置")).Clicked() {
		id, draft := d.page.ID, *p
		s.botOperation(d, func() (func(), error) { return func() { s.bots.dialog = nil }, s.App.SavePatrol(id, draft) })
	}
	if p.Last.IsZero() && !p.On {
		return
	}
	id := d.page.ID
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		railGroup(c, pal, tx("建议"))
		ui.Spacer(c)
		if p.On && smallButton(c, btnSecondary, tx("立即巡视")).Tooltip(tx("按已保存的设置巡视一次")).Clicked() {
			s.botOperation(d, func() (func(), error) {
				got, err := s.App.PatrolNow(context.Background(), id)
				return func() {
					// What is being edited above stays.
					p := &d.page.Patrol
					p.On, p.Items, p.Last, p.Result = got.On, got.Items, got.Last, got.Result
				}, err
			})
		}
	})
	if !p.Last.IsZero() {
		line := fmt.Sprintf(tx("上次巡视 · %s"), p.Last.Local().Format(time.DateTime))
		if p.Result != "" {
			line += " · " + p.Result
		}
		botHint(c, line)
	}
	for _, v := range p.Items {
		cardBox(c, pal, cardPlain).Padding(12).Gap(8).Key("suggest-" + v.ID).Children(func() {
			ui.Text(c, v.Title).FontSize(13).FontWeight(600)
			if v.Why != "" {
				botHint(c, v.Why)
			}
			ui.Text(c, v.Ask).FontSize(13).Selectable()
			ui.Row(c).Gap(8).Children(func() {
				if smallButton(c, btnPrimary, tx("开始")).Tooltip(tx("把这句话放进会话输入框，由你发送")).Clicked() {
					s.decideSuggestion(d, v.ID, true)
				}
				if smallButton(c, btnGhost, tx("忽略")).Tooltip(tx("以后不再提这条建议")).Clicked() {
					s.decideSuggestion(d, v.ID, false)
				}
				if v.Link != "" && smallButton(c, btnGhost, tx("打开链接")).Tooltip(v.Link).Clicked() {
					openURL(v.Link)
				}
			})
		})
	}
}

// decideSuggestion takes a suggestion off the list; a started one waits in
// the bot's message box for the owner to send.
func (s *Shell) decideSuggestion(d *botDialog, suggestion string, start bool) {
	id, home := d.page.ID, d.page.Home
	s.botOperation(d, func() (func(), error) {
		p, v, err := s.App.DecideSuggestion(id, suggestion, start)
		return func() {
			d.page.Patrol.Items = p.Items
			if !start {
				return
			}
			s.bots.dialog = nil
			s.openBotPage(home, id)
			in := &s.botChatState(botPage(home, id)).input
			text := v.Ask
			if strings.TrimSpace(*in) != "" {
				text = *in + "\n" + text
			}
			setDraft(in, text)
		}, err
	})
}

func confirmNoteLabel(act string) string {
	switch act {
	case "忘记":
		return tx("确认忘记")
	case "撤销":
		return tx("确认撤销")
	case "移除":
		return tx("确认移除")
	case "删除群聊":
		return tx("确认删除群聊")
	}
	return tx("确认") + tx(act)
}
