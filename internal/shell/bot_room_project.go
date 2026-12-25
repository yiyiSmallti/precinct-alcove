package shell

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// A project group's settings are the fields that make a group a project:
// its goal, its working agreement, the project its cards share, how many
// cards work at once and the spending limit, its key points, and the pause.
// Each field saves on its own, so a refusal (the app's own words) lands
// beside the field it is about and leaves the others as they were typed.

// roomProject is the draft of a project group's settings, by dialog.
type roomProject struct {
	goal, rules         string
	activeCards, tokens string // "" is the default
	newPoint            string
	// renaming is the key point whose title is being changed, and rename
	// what is typed for it.
	renaming, rename string
	// errs are what the app refused, by field.
	errs map[string]string
	// told is set once a saved agreement has been told to the cards at
	// work, so that is said once under the field.
	told bool
	// busy is the field whose save is under way.
	busy string
	// loadedFor is the room the drafts were filled from, so they are filled
	// once and not over what is typed.
	loadedFor string
}

// fill takes the room's saved values into the drafts, once per room.
func (p *roomProject) fill(r bots.Room) {
	if p.loadedFor == r.ID {
		return
	}
	p.loadedFor = r.ID
	p.goal, p.rules = r.Goal, r.Rules
	p.activeCards, p.tokens = "", ""
	if r.Limits.ActiveCards > 0 {
		p.activeCards = strconv.Itoa(r.Limits.ActiveCards)
	}
	if r.Limits.Tokens > 0 {
		p.tokens = strconv.Itoa(r.Limits.Tokens)
	}
	p.errs, p.told = nil, false
}

// saved takes the room's value of one field back into its draft after that
// field was saved, leaving what is typed in the others.
func (p *roomProject) saved(field string, r bots.Room) {
	switch field {
	case "goal":
		p.goal = r.Goal
	case "rules":
		p.rules = r.Rules
	case "limits":
		p.activeCards, p.tokens = "", ""
		if r.Limits.ActiveCards > 0 {
			p.activeCards = strconv.Itoa(r.Limits.ActiveCards)
		}
		if r.Limits.Tokens > 0 {
			p.tokens = strconv.Itoa(r.Limits.Tokens)
		}
	}
}

func (p *roomProject) err(field string) string { return p.errs[field] }

// fieldErr is the app's refusal under a field, in its own words.
func fieldErr(c *ui.Context, text string) {
	if text == "" {
		return
	}
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().Danger).Selectable()
}

// validLimit reports whether a cap reads as one: empty, or a number.
func validLimit(s string) bool {
	s = strings.TrimSpace(s)
	_, err := strconv.Atoi(s)
	return s == "" || err == nil // the app says what is wrong with a negative one
}

func (p *roomProject) limitsChanged(r bots.Room) bool {
	return validLimit(p.activeCards) && validLimit(p.tokens) && p.limits() != r.Limits
}

// unsavedRoomFields are the saves of what is typed in the project fields and
// not saved on its own yet.
func (s *Shell) unsavedRoomFields(d *botDialog) []func(id string) (bots.Room, error) {
	p, r := &d.project, d.room
	if p.loadedFor != r.ID {
		return nil
	}
	var out []func(id string) (bots.Room, error)
	if goal := strings.TrimSpace(p.goal); goal != r.Goal {
		out = append(out, func(id string) (bots.Room, error) { return s.App.SetRoomGoal(id, goal) })
	}
	if rules := strings.TrimSpace(p.rules); rules != r.Rules {
		out = append(out, func(id string) (bots.Room, error) { return s.App.SetRoomRules(id, rules) })
	}
	if limits := p.limits(); p.limitsChanged(r) {
		out = append(out, func(id string) (bots.Room, error) { return s.App.SetRoomLimits(id, limits) })
	}
	return out
}

// limits is the draft's caps: an empty field is the default (zero).
func (p *roomProject) limits() bots.RoomLimits {
	to := func(s string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(s))
		return n
	}
	return bots.RoomLimits{ActiveCards: to(p.activeCards), Tokens: to(p.tokens)}
}

// roomProjectForm is the project part of 群设置: the goal first, then all
// that follows from it once there is one. An empty cap shows the default
// it stands for.
func (s *Shell) roomProjectForm(c *ui.Context, pal *palette, d *botDialog) {
	p := &d.project
	p.fill(d.room)

	// The goal: the one thing that turns a group into a project group.
	botHint(c, tx("写了目标，群里的 Bot 就能领活。"))
	areaField(c, pal, &p.goal, btnM, p.busy != "goal").Lines(1, 4).Label(tx("目标")).Placeholder(tx("这个群要做成什么"))
	// The way to save shows while the goal is being written or changed (a
	// group with one may lose it again); with nothing typed and nothing
	// saved there is nothing to save.
	if strings.TrimSpace(p.goal) != d.room.Goal || p.err("goal") != "" {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("保存目标"), p.busy != "goal").Key("room-save:goal").Clicked() {
				s.saveRoomField(d, "goal")
			}
			fieldErr(c, p.err("goal"))
		})
	}
	if strings.TrimSpace(d.room.Goal) == "" {
		return
	}
	ui.Box(c).Height(4)

	// The working agreement: saved, the cards already at work are told.
	botHint(c, tx("约定 · 每张卡片都会带上"))
	areaField(c, pal, &p.rules, btnM, p.busy != "rules").Lines(3, 10).Label(tx("约定")).Placeholder(tx("大家一起守的规矩，比如先写测试再改代码"))
	if strings.TrimSpace(p.rules) != d.room.Rules || p.err("rules") != "" {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("保存约定"), p.busy != "rules").Key("room-save:rules").Clicked() {
				s.saveRoomField(d, "rules")
			}
			fieldErr(c, p.err("rules"))
		})
	}
	if p.told {
		ui.Text(c, tx("已保存，正在做的卡片会收到通知。")).FontSize(12).TextColor(c.Theme().TextMuted)
	}

	// The project the group's cards share: its own, made with its first
	// card, or an existing personal project picked among the chips (the
	// same chips as the members above, so the dialog stays one form).
	ui.Text(c, tx("项目")).FontSize(12).TextColor(pal.subtle)
	if d.room.WorkspaceID == "" {
		botHint(c, tx("派第一张卡片时自动新建；也可以换成已有的个人项目。"))
	} else {
		botHint(c, fmt.Sprintf(tx("现在用「%s」。"), s.roomProjectName(d.room.WorkspaceID)))
	}
	ui.Row(c).Wrap().Gap(8).Children(func() {
		for _, o := range s.roomProjectOptions(d.room.WorkspaceID) {
			if botToggle(c, pal, "room-ws:"+o.id, o.text, o.on) && !o.on && p.busy == "" {
				s.saveRoomWorkspace(d, o.id)
			}
		}
	})
	fieldErr(c, p.err("workspace"))

	// Caps: an empty field is the default, and the default is said under
	// each.
	botHint(c, tx("同时进行几张卡片、一共最多用多少；留空就是默认值。"))
	ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			textField(c, pal, &p.activeCards, btnM, p.busy != "limits").Label(tx("同时进行几张")).Placeholder(strconv.Itoa(bots.DefaultRoomActiveCards))
			ui.Text(c, limitNote(p.activeCards, bots.DefaultRoomActiveCards)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			textField(c, pal, &p.tokens, btnM, p.busy != "limits").Label(tx("用量上限")).Placeholder(strconv.Itoa(bots.DefaultRoomTokens))
			ui.Text(c, limitNote(p.tokens, bots.DefaultRoomTokens)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
	})
	fieldErr(c, p.err("limits"))
	if p.limitsChanged(d.room) {
		if usableButton(c, btnSecondary, tx("保存上限"), p.busy != "limits").Key("room-save:limits").Clicked() {
			s.saveRoomField(d, "limits")
		}
	}
	ui.Box(c).Height(4)

	// Key points: one may be added, an open one renamed, and a waiting one
	// confirmed by the owner.
	ui.Text(c, tx("关键节点")).FontSize(12).FontWeight(600)
	botHint(c, tx("成员把节点标为到达后会暂停，等你看一眼再继续。"))
	for i := range d.room.Milestones {
		ms := d.room.Milestones[i]
		ui.Row(c).Key("room-point:" + ms.ID).Gap(8).AlignItems(ui.Center).Children(func() {
			stateMark(c, pal, roomPointMark(ms.State))
			if p.renaming == ms.ID {
				textField(c, pal, &p.rename, btnS, true).Label(tx("节点名字")).Grow(1)
				if smallUsableButton(c, btnSecondary, tx("保存"), strings.TrimSpace(p.rename) != "").Key("room-point-save").Clicked() {
					title := p.rename
					p.renaming = ""
					s.changeRoom(d, "point", func(id string) (bots.Room, error) {
						return s.App.UpdateRoomMilestone(id, ms.ID, title, "")
					})
				}
				if smallButton(c, btnGhost, tx("取消")).Key("room-point-cancel").Clicked() {
					p.renaming = ""
				}
				return
			}
			ui.Text(c, ms.Title).FontSize(13).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			switch ms.State {
			case bots.MilestoneWaiting:
				ui.Text(c, tx("等你确认")).FontSize(11.5).TextColor(pal.waiting).Shrink(0)
				if smallButton(c, btnPrimary, tx("看过了")).Key("room-point-ok:" + ms.ID).Clicked() {
					s.roomConfirmPoint(d.room, ms.ID, d)
				}
			case bots.MilestoneDone:
				ui.Text(c, tx("已确认")).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			default:
				if smallButton(c, btnGhost, tx("改名")).Key("room-point-rename:" + ms.ID).Clicked() {
					p.renaming, p.rename = ms.ID, ms.Title
				}
			}
		})
	}
	if len(d.room.Milestones) < bots.MaxRoomMilestones {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			textField(c, pal, &p.newPoint, btnM, true).Grow(1).Label(tx("新的关键节点")).Placeholder(tx("做到哪一步要你亲自看一眼"))
			if smallUsableButton(c, btnSecondary, tx("添加"), strings.TrimSpace(p.newPoint) != "").Key("room-point-add").Clicked() {
				title := p.newPoint
				p.newPoint = ""
				s.changeRoom(d, "point", func(id string) (bots.Room, error) { return s.App.AddRoomMilestone(id, title) })
			}
		})
	}
	fieldErr(c, p.err("point"))

	// The pause: the owner's own; a spending pause goes on with 继续 once
	// the limit allows, and a waiting key point is confirmed above.
	ui.Box(c).Height(4)
	if d.room.PausedByOwner || d.room.PausedByTokens {
		if button(c, btnPrimary, tx("继续")).Key("room-resume").Clicked() {
			s.changeRoom(d, "pause", func(id string) (bots.Room, error) { return s.App.ResumeRoom(id) })
		}
	} else {
		if button(c, btnSecondary, tx("暂停")).Key("room-pause").Clicked() {
			s.changeRoom(d, "pause", func(id string) (bots.Room, error) { return s.App.PauseRoom(id, "") })
		}
		botHint(c, tx("暂停后不再派新卡片，正在做的会做完这一轮。"))
	}
	fieldErr(c, p.err("pause"))
}

// limitNote is the line under a cap: what an empty field stands for, or the
// typed number as it reads.
func limitNote(typed string, def int) string {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return fmt.Sprintf(tx("留空默认 %d"), def)
	}
	if !validLimit(typed) {
		return tx("请填数字")
	}
	return tx("现在：") + typed
}

// roomPointMark is a key point's mark: done, waiting on the owner, or open.
func roomPointMark(state string) mark {
	switch state {
	case bots.MilestoneDone:
		return markDone
	case bots.MilestoneWaiting:
		return markWait
	}
	return markRest
}

// roomProjectName is the project's name as the window says it.
func (s *Shell) roomProjectName(id string) string {
	if w := s.find(id); w != nil {
		return s.wsName(*w)
	}
	return tx("项目")
}

// roomProjectOptions are the personal projects the group may use instead of
// its own: the existing ones but the default folder's.
func (s *Shell) roomProjectOptions(current string) []pickOption {
	var opts []pickOption
	for _, w := range s.workspaces {
		if w.OwnerName() != workspace.Personal || w.ID == s.scratchID {
			continue
		}
		opts = append(opts, pickOption{id: w.ID, text: s.wsName(w), on: w.ID == current})
	}
	return opts
}

// saveRoomField saves the goal, the agreement or the caps from the drafts.
func (s *Shell) saveRoomField(d *botDialog, field string) {
	p := &d.project
	var change func(id string) (bots.Room, error)
	switch field {
	case "goal":
		goal := p.goal
		change = func(id string) (bots.Room, error) { return s.App.SetRoomGoal(id, goal) }
	case "rules":
		rules := p.rules
		change = func(id string) (bots.Room, error) { return s.App.SetRoomRules(id, rules) }
	case "limits":
		limits := p.limits()
		change = func(id string) (bots.Room, error) { return s.App.SetRoomLimits(id, limits) }
	default:
		return
	}
	s.changeRoom(d, field, change)
}

func (s *Shell) saveRoomWorkspace(d *botDialog, workspaceID string) {
	s.changeRoom(d, "workspace", func(id string) (bots.Room, error) { return s.App.SetRoomWorkspace(id, workspaceID) })
}

// changeRoom runs one change of a group's project fields and brings the
// answer back: a refusal under the field it is about, else the room's new
// copy in the dialog and the window, and the board read again.
func (s *Shell) changeRoom(d *botDialog, field string, change func(id string) (bots.Room, error)) {
	p := &d.project
	id := d.room.ID
	p.busy, p.errs, p.told = field, nil, false
	go func() {
		r, err := change(id)
		s.post(func() {
			if d != s.bots.dialog {
				return
			}
			p.busy = ""
			if err != nil {
				p.errs = map[string]string{field: describe(err)}
				return
			}
			d.room = r
			s.storeRoomLocal(r)
			p.saved(field, r)
			p.told = field == "rules"
			s.loadContacts()
		})
	}()
}
