package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A project group's overview is the strip over its conversation: what the
// group is for, which project its cards share, how its cards are going and
// what it waits on. A pause is said in the strip's own words, loud, with the
// one button that goes on; the owner's pause and a key point waiting for
// confirmation are told apart, and going on never confirms the key point.

// roomSummary is what the strip says, read from the window's copy of the
// board so it never waits on the app.
type roomSummary struct {
	goal         string
	projectID    string // "" until the group has a project
	projectName  string
	active       int
	queued       int
	done         int
	waitingCards int // cards that wait on the owner
	waitingPoint *bots.Milestone
	ownerPause   string // why the owner paused, "" when not paused by them
	tokenPause   bool
	over         bool // cards queued because the group is at its limit
}

// roomSummaryOf counts the group's cards as the task page groups them.
func (s *Shell) roomSummaryOf(room bots.Room) roomSummary {
	var v roomSummary
	v.goal = strings.TrimSpace(room.Goal)
	if v.goal == "" {
		return v
	}
	if room.WorkspaceID != "" {
		v.projectID = room.WorkspaceID
		if w := s.find(room.WorkspaceID); w != nil {
			v.projectName = s.wsName(*w)
		} else {
			v.projectName = tx("项目")
		}
	}
	v.tokenPause = room.PausedByTokens
	if room.PausedByOwner {
		v.ownerPause = room.OwnerPauseReason
		if v.ownerPause == "" {
			v.ownerPause = tx("你暂停了这个群")
		}
	}
	for i := range room.Milestones {
		if room.Milestones[i].State == bots.MilestoneWaiting {
			v.waitingPoint = &room.Milestones[i]
			break
		}
	}
	limit, _ := room.EffectiveLimits()
	for _, it := range s.boardItems() {
		if it.Room != room.ID || it.ReadOnly || it.Plugin != "" {
			continue
		}
		m, _ := itemMark(it)
		switch m {
		case markWait:
			v.waitingCards++
		case markRun:
			v.active++
		case markDone:
			v.done++
		default:
			if it.State == board.Queued || it.State == board.Proposed {
				v.queued++
			}
		}
	}
	if v.queued > 0 && v.active >= limit {
		v.over = true
	}
	return v
}

// waitsOn is what the strip says the group waits on, most urgent first.
func (v roomSummary) waitsOn() string {
	switch {
	case v.waitingPoint != nil:
		return fmt.Sprintf(tx("在等你确认关键节点「%s」"), v.waitingPoint.Title)
	case v.ownerPause != "":
		return tx("在等你说继续")
	case v.tokenPause:
		return tx("用量到了上限，在等你说继续")
	case v.over:
		return txn("%d 张卡片排队等前面的做完", v.queued)
	}
	return ""
}

// roomOverview draws the strip over a group's conversation. A room with no
// goal has only the way to write one; a room with one has the goal, its
// project and its cards, and above them a pause when there is one.
func (s *Shell) roomOverview(c *ui.Context, pal *palette, room bots.Room) {
	v := s.roomSummaryOf(room)
	if v.goal == "" {
		ui.Row(c).Key("room-overview").Shrink(0).Padding(8, 32).Children(func() {
			ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Children(func() {
				if smallButton(c, btnSecondary, tx("写上目标")).Key("room-goal").Clicked() {
					s.openRoomSettings(room)
				}
			})
		})
		return
	}
	if room.Paused {
		s.roomPauseBar(c, pal, room, v)
	}
	ui.Row(c).Key("room-overview").Shrink(0).Padding(8, 32).Children(func() {
		ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx("目标")+tx("：")+v.goal).FontSize(13).FontWeight(600).Shrink(1).MinWidth(0).MaxLines(2).Ellipsis("…").Tooltip(v.goal)
				if smallButton(c, btnGhost, tx("改目标")).Key("room-goal").Clicked() {
					s.openRoomSettings(room)
				}
			})
			var facts []string
			if v.projectID != "" {
				facts = append(facts, tx("项目")+tx("：")+v.projectName)
			} else {
				facts = append(facts, tx("项目")+tx("：")+tx("派第一张卡片时自动新建"))
			}
			facts = append(facts, fmt.Sprintf(tx("进行中 %d · 排队 %d · 完成 %d"), v.active, v.queued, v.done))
			if v.waitingCards > 0 {
				facts = append(facts, txn("%d 张在等你", v.waitingCards))
			}
			if w := v.waitsOn(); w != "" {
				facts = append(facts, w)
			}
			ui.Text(c, strings.Join(facts, " · ")).FontSize(12).TextColor(pal.subtle).Wrap()
			if v.projectID != "" {
				if smallButton(c, btnGhost, tx("打开项目")).Key("room-project").Clicked() {
					s.openRoomProject(v.projectID)
				}
			}
		})
	})
}

// roomPauseBar is the loud line of a paused group: why it stands still and
// the one button that goes on. The owner's pause and a key point waiting for
// confirmation are two different pauses with two different buttons: 继续
// does not confirm the key point, so with one waiting the button is 看过了，继续
// and says what still waits.
func (s *Shell) roomPauseBar(c *ui.Context, pal *palette, room bots.Room, v roomSummary) {
	t := c.Theme()
	ui.Row(c).Key("room-paused").Shrink(0).Padding(0, 32, 8).Children(func() {
		ui.Row(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(radL).
			Background(pal.waitFill).Border(1, pal.waitEdge).Children(func() {
			ui.Icon(c, icClock).Size(15, 15).TextColor(pal.waiting.Mix(t.Text, 0.25)).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				var causes []string
				if v.ownerPause != "" {
					causes = append(causes, v.ownerPause)
				}
				if v.tokenPause {
					causes = append(causes, tx("用量到了上限"))
				}
				if len(causes) == 0 {
					causes = append(causes, tx("群已暂停"))
				}
				ui.Text(c, tx("已暂停")+tx("：")+strings.Join(causes, tx("；"))).FontSize(13).FontWeight(600).Wrap()
				if v.waitingPoint != nil {
					ui.Text(c, fmt.Sprintf(tx("在等你确认关键节点「%s」"), v.waitingPoint.Title)).FontSize(12).Wrap().TextColor(t.TextMuted)
				}
			})
			switch {
			case v.waitingPoint != nil:
				if button(c, btnPrimary, tx("看过了，继续")).Key("room-confirm-point").Clicked() {
					s.roomConfirmPoint(room, v.waitingPoint.ID, nil)
				}
			case v.ownerPause != "" || v.tokenPause:
				if button(c, btnPrimary, tx("继续")).Key("room-resume").Clicked() {
					s.roomResume(room.ID)
				}
			}
		})
	})
}

// openRoomProject goes to the project the group's cards share; one the
// window has not listed yet (made with the group's first card a moment ago)
// is read here.
func (s *Shell) openRoomProject(id string) {
	if s.find(id) == nil {
		if s.App == nil || s.App.Workspaces == nil {
			return
		}
		w, err := s.App.Workspaces.Find(id)
		if err != nil || w == nil {
			return
		}
		s.workspaces = append(s.workspaces, *w)
	}
	s.view(id)
	s.focus(id)
}

// roomResume clears the owner's pause and a pause for the spending limit; a
// key point waiting for confirmation stays waiting.
func (s *Shell) roomResume(id string) {
	s.roomGo(id, tx("没继续成："), func(id string) (bots.Room, error) { return s.App.ResumeRoom(id) }, nil)
}

// roomConfirmPoint marks a waiting key point confirmed, which goes on from
// the pause it caused; other pauses (the owner's own, the spending limit)
// stay as they were and the strip keeps saying so. The dialog, when the
// settings are open, is told too.
func (s *Shell) roomConfirmPoint(room bots.Room, milestoneID string, d *botDialog) {
	s.roomGo(room.ID, tx("没确认成："), func(id string) (bots.Room, error) {
		return s.App.ConfirmRoomMilestone(id, milestoneID)
	}, d)
}

// roomGo runs one change of a group made from its page and brings the room's
// new copy back to the window, and to the settings dialog when it is open.
func (s *Shell) roomGo(id, failed string, change func(id string) (bots.Room, error), d *botDialog) {
	go func() {
		r, err := change(id)
		s.post(func() {
			if err != nil {
				s.notice = failed + describe(err)
				return
			}
			s.storeRoomLocal(r)
			if d != nil && d == s.bots.dialog {
				d.room = r
			}
			s.loadContacts()
		})
	}()
}
