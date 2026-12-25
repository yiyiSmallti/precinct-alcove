package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// A group chat with a goal is a project group: its cards share one project,
// one budget and one set of rules. Pausing stops new cards from starting
// while cards already working finish their turn; milestones pause the group
// until the owner confirms them.

// RoomOverview is what the group page and plugins see of a project group:
// its room (goal, rules, project, pause and milestones), card counts,
// spending and what it waits on.
type RoomOverview struct {
	Room          bots.Room      `json:"room"`
	WorkspaceName string         `json:"workspaceName,omitempty"`
	WorkspaceDir  string         `json:"workspaceDir,omitempty"`
	TotalCards    int            `json:"totalCards"`
	ActiveCards   int            `json:"activeCards"`
	QueuedCards   int            `json:"queuedCards"`
	DoneCards     int            `json:"doneCards"`
	WaitingCards  int            `json:"waitingCards,omitempty"`
	CardCounts    map[string]int `json:"cardCounts,omitempty"`
	Tokens        int            `json:"tokens"`
	TokenLimit    int            `json:"tokenLimit"`
	ActiveLimit   int            `json:"activeLimit"`
	Waiting       []string       `json:"waiting,omitempty"`
}

// GetRoom is one room as stored.
func (a *App) GetRoom(id string) (bots.Room, error) {
	ar, ok, err := a.roomByID(id)
	if err != nil {
		return bots.Room{}, err
	}
	if !ok {
		return bots.Room{}, errors.New("没有这个群聊")
	}
	return ar, nil
}

func (a *App) roomMemberFor(by, roomID string) (bots.Room, error) {
	ar, ok, err := a.roomByID(roomID)
	if err != nil {
		return bots.Room{}, err
	}
	if !ok {
		return bots.Room{}, errCard("没有这个群聊")
	}
	member := strings.TrimSpace(by)
	if bare, ok := strings.CutPrefix(member, "bot:"); ok {
		member = bare
	}
	if member == "" || !ar.HasMember(member) {
		return bots.Room{}, errCard("「%s」不是群「%s」的成员", by, ar.Name)
	}
	return ar, nil
}

// SetRoomGoal sets the group's goal. Cards can only be given to a group
// that has one.
func (a *App) SetRoomGoal(id, goal string) (bots.Room, error) {
	goal = strings.TrimSpace(goal)
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		list[i].Goal = goal
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

// SetRoomRules sets the group's working agreement, bumps its version and
// tells cards already with their bot what changed by adding a comment the
// brain receives through the normal comment delivery (tellMissed/tellCard).
// If the comment cannot be stored (the card has its 200 comments) the new
// rules are still told to the brain directly and RulesRev still updates.
// Cards still queued simply get the newest rules when they are dispatched.
func (a *App) SetRoomRules(id, rules string) (bots.Room, error) {
	rules = strings.TrimSpace(rules)
	if len(rules) > bots.MaxRoomRules {
		return bots.Room{}, errCard("群约定最多 %d KiB", bots.MaxRoomRules>>10)
	}
	var out bots.Room
	var oldRules string
	changed := false
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		oldRules = list[i].Rules
		if oldRules != rules {
			list[i].Rules = rules
			list[i].RulesRev++
			changed = true
		}
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	if err != nil {
		return bots.Room{}, err
	}
	if changed {
		a.notifyRoomRulesChanged(id, oldRules, rules, out.RulesRev)
	}
	return out, nil
}

func clipRoomText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	b := []byte(s[:max])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b) + "…"
}

// roomRulesComment says what changed in at most a comment's 4 KiB. The new
// agreement is included whole when it fits, else the changed middle of its
// lines is shown as a difference.
func roomRulesComment(oldRules, newRules string, rev int) string {
	if newRules == "" {
		return fmt.Sprintf("群约定已清空（第 %d 版）", rev)
	}
	head := fmt.Sprintf("群约定更新为第 %d 版：\n%s", rev, newRules)
	if len(head) <= 4000 {
		return head
	}
	oldLines, newLines := strings.Split(oldRules, "\n"), strings.Split(newRules, "\n")
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "群约定更新为第 %d 版，变化如下：\n", rev)
	for _, line := range oldLines[prefix : len(oldLines)-suffix] {
		fmt.Fprintf(&sb, "- %s\n", line)
	}
	for _, line := range newLines[prefix : len(newLines)-suffix] {
		fmt.Fprintf(&sb, "+ %s\n", line)
	}
	return clipRoomText(sb.String(), 4000)
}

// applyCardRules updates one card to room's current rules. A stored comment
// is the normal notice; if the card already has its comment limit, the new
// rules are still sent directly to the brain after RulesRev is saved.
func (a *App) applyCardRules(cardID string, oldRules string, room bots.Room) bool {
	store, c, ok := a.cardStore(cardID)
	if !ok || c.Room != room.ID || board.Terminal(c.State) || c.RulesRev >= room.RulesRev || !c.Delivered {
		return false
	}
	before := c
	text := roomRulesComment(oldRules, room.Rules, room.RulesRev)
	commented, updatedNow := false, false
	updated, err := store.Update(cardID, func(x *board.Card) error {
		if x.Room != room.ID || board.Terminal(x.State) || x.RulesRev >= room.RulesRev || !x.Delivered {
			return nil
		}
		id := fmt.Sprintf("rules-%d-%s", room.RulesRev, x.ID)
		if err := x.Discuss("comment", id, text, a.now()); err == nil {
			commented = true
		}
		x.RulesRev = room.RulesRev
		updatedNow = true
		return nil
	})
	if err != nil || !updatedNow {
		return false
	}
	if updated.Delivered && !board.Terminal(updated.State) {
		if commented {
			a.tellMissed(context.Background(), before, updated)
		} else {
			a.tellCard(context.Background(), updated, fmt.Sprintf("%s-rules-%d", updated.ID, room.RulesRev), "更新了群约定", text)
		}
	}
	return true
}

func (a *App) notifyRoomRulesChanged(roomID, oldRules, newRules string, rev int) {
	room, ok, err := a.roomByID(roomID)
	if err != nil || !ok {
		return
	}
	changed := false
	for _, c := range a.roomCards(roomID) {
		if c.Room != roomID || board.Terminal(c.State) || c.RulesRev >= rev || !c.Delivered {
			continue // queued cards take the newest rules at dispatch
		}
		if a.applyCardRules(c.ID, oldRules, room) {
			changed = true
		}
	}
	if changed {
		a.boardChanged()
	}
}

// recheckDeliveredCardRules catches a rules edit that landed while the card
// was between CardAssigned and Delivered being saved: that edit saw
// Delivered=false and skipped the card, so the new version is told here.
func (a *App) recheckDeliveredCardRules(ctx context.Context, cardID string) {
	_ = ctx
	c, err := a.homeCardGet(cardID)
	if err != nil || c.Room == "" || !c.Delivered || board.Terminal(c.State) {
		return
	}
	room, ok, err := a.roomByID(c.Room)
	if err != nil || !ok || c.RulesRev >= room.RulesRev {
		return
	}
	if a.applyCardRules(c.ID, "", room) {
		a.boardChanged()
	}
}

// SetRoomLimits sets the group's caps; zero fields mean defaults
// (12 cards at once, 2,000,000 tokens). Raising the token limit above what
// the group spent clears a token pause and starts its threshold afresh.
func (a *App) SetRoomLimits(id string, limits bots.RoomLimits) (bots.Room, error) {
	if limits.ActiveCards < 0 || limits.Tokens < 0 {
		return bots.Room{}, errCard("群上限不能是负数")
	}
	a.bots.roomCost.Lock()
	spent := a.roomTokens(id)
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		_, oldLimit := list[i].EffectiveLimits()
		list[i].Limits = limits
		_, newLimit := list[i].EffectiveLimits()
		if newLimit != oldLimit {
			list[i].TokenBaseline = 0
			if spent < newLimit {
				list[i].PausedByTokens = false
			}
		}
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	if err != nil {
		a.bots.roomCost.Unlock()
		return bots.Room{}, err
	}
	a.checkRoomTokenLimitLocked(id)
	if now, ok, err := a.roomByID(id); err == nil && ok {
		out = now
	}
	a.bots.roomCost.Unlock()
	return out, nil
}

// PauseRoom pauses the group by the owner: no new card is dispatched and
// queued cards do not start until resumed; cards already running finish
// their turn. Other pause causes (token cap, waiting milestone) stay intact.
func (a *App) PauseRoom(id, reason string) (bots.Room, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "主人暂停了群"
	}
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		list[i].PausedByOwner = true
		list[i].OwnerPauseReason = reason
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

// ResumeRoom clears the owner pause and any token pause, remembering the
// spending at that moment so another full token limit is spent before the
// token cap pauses the group again. A waiting milestone stays paused until
// confirmed.
func (a *App) ResumeRoom(id string) (bots.Room, error) {
	a.bots.roomCost.Lock()
	defer a.bots.roomCost.Unlock()
	spent := a.roomTokens(id)
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		list[i].PausedByOwner = false
		list[i].OwnerPauseReason = ""
		if list[i].PausedByTokens {
			list[i].PausedByTokens = false
			list[i].TokenBaseline = spent
		}
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

// SetRoomWorkspace picks an existing personal project for the group. Every
// group card uses it; a group with no project yet gets one made from its
// name when its first card is given.
func (a *App) SetRoomWorkspace(id, workspaceID string) (bots.Room, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID != "" {
		w, err := a.Workspaces.Find(workspaceID)
		if err != nil || w == nil {
			return bots.Room{}, errCard("工作区不存在或已移除")
		}
		if w.OwnerName() != workspace.Personal {
			return bots.Room{}, errCard("群项目只能使用个人工作区")
		}
		if w.Missing() {
			return bots.Room{}, errCard("工作区文件夹已经不在了")
		}
		for _, c := range a.roomCards(id) {
			if !board.Terminal(c.State) && (c.State == board.Running || c.State == board.Planning || c.Hand != nil) {
				return bots.Room{}, errCard("群里有卡片正在运行，请先停下再换项目")
			}
		}
	}
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		list[i].WorkspaceID = workspaceID
		list[i].PendingProjectDir = ""
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	if err != nil {
		return bots.Room{}, err
	}
	if workspaceID != "" {
		changed := false
		for _, c := range a.roomCards(id) {
			if board.Terminal(c.State) || c.WorkspaceID == workspaceID {
				continue
			}
			if _, err := a.homeCardUpdate(c.ID, func(x *board.Card) error {
				if x.Room == id && !board.Terminal(x.State) {
					x.WorkspaceID, x.PendingProjectDir = workspaceID, ""
				}
				return nil
			}); err != nil {
				return out, err
			}
			changed = true
		}
		if changed {
			a.boardChanged()
		}
	}
	return out, nil
}

// ensureRoomWorkspace makes the group's project on first need, resuming an
// interrupted creation from PendingProjectDir, and returns the bound room.
// One App-wide lock makes concurrent first cards share one folder.
func (a *App) ensureRoomWorkspace(ctx context.Context, roomID string) (bots.Room, error) {
	a.bots.roomProj.Lock()
	defer a.bots.roomProj.Unlock()
	room, ok, err := a.roomByID(roomID)
	if err != nil {
		return bots.Room{}, err
	}
	if !ok {
		return bots.Room{}, errCard("没有这个群聊")
	}
	if room.WorkspaceID != "" {
		return room, nil
	}
	if !filepath.IsAbs(a.ScratchDir()) {
		return bots.Room{}, errCard("未配置可用的工作区根目录")
	}
	setPending := func(dir string) (bool, error) {
		claimed := false
		err := a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
			if list[i].WorkspaceID == "" {
				list[i].PendingProjectDir = dir
				claimed = true
			}
			return list, nil
		})
		return claimed, err
	}
	clearPending := func(dir string) {
		_ = a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
			if list[i].PendingProjectDir == dir {
				list[i].PendingProjectDir = ""
			}
			return list, nil
		})
	}
	bound := func() (string, error) {
		r, ok, err := a.roomByID(roomID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errors.New("群聊已删除")
		}
		return r.WorkspaceID, nil
	}
	w, err := a.ensureNamedProject(ctx, room.Name, room.PendingProjectDir, setPending, clearPending, bound)
	if err != nil {
		return bots.Room{}, err
	}
	var out bots.Room
	err = a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		if list[i].WorkspaceID == "" {
			list[i].WorkspaceID = w.ID
			list[i].PendingProjectDir = ""
		}
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

func validMilestoneTitle(title string) error {
	if title == "" {
		return errCard("节点标题不能为空")
	}
	if utf8.RuneCountInString(title) > bots.MaxMilestoneTitle {
		return errCard("节点标题最多 %d 字", bots.MaxMilestoneTitle)
	}
	return nil
}

// AddRoomMilestone appends a key point to the group.
func (a *App) AddRoomMilestone(id, title string) (bots.Room, error) {
	title = strings.TrimSpace(title)
	if err := validMilestoneTitle(title); err != nil {
		return bots.Room{}, err
	}
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		if len(list[i].Milestones) >= bots.MaxRoomMilestones {
			return nil, errCard("节点最多 %d 个", bots.MaxRoomMilestones)
		}
		mid := "ms-" + shortRandHex(6)
		for slices.ContainsFunc(list[i].Milestones, func(m bots.Milestone) bool { return m.ID == mid }) {
			mid = "ms-" + shortRandHex(6)
		}
		list[i].Milestones = append(list[i].Milestones, bots.Milestone{ID: mid, Title: title, State: bots.MilestoneOpen, At: a.now()})
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

// UpdateRoomMilestone changes a milestone's title and/or state (owner).
// Passing an empty title or state leaves that part unchanged; changing only
// the title keeps At as it was instead of refreshing it.
func (a *App) UpdateRoomMilestone(id, milestoneID, title, state string) (bots.Room, error) {
	title = strings.TrimSpace(title)
	if title != "" {
		if err := validMilestoneTitle(title); err != nil {
			return bots.Room{}, err
		}
	}
	if state != "" && !bots.ValidMilestoneState(state) {
		return bots.Room{}, errCard("节点状态只能是 open、waiting 或 done")
	}
	var out bots.Room
	err := a.mutateRoom(id, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		j := slices.IndexFunc(list[i].Milestones, func(m bots.Milestone) bool { return m.ID == milestoneID })
		if j < 0 {
			return nil, errCard("没有这个节点")
		}
		ms := &list[i].Milestones[j]
		if title != "" {
			ms.Title = title
		}
		if state != "" && state != ms.State {
			ms.State = state
			ms.At = a.now()
		}
		list[i].SyncPause()
		out = list[i]
		return list, nil
	})
	return out, err
}

// memberMilestone is what a group member (rooms.milestone) may do: add a
// milestone, rename an open one, or mark an open one waiting. Waiting and
// done milestones are the owner's to change.
func (a *App) memberMilestone(roomID, milestoneID, action, title string) (bots.Room, error) {
	title = strings.TrimSpace(title)
	switch action {
	case "add":
		return a.AddRoomMilestone(roomID, title)
	case "rename":
		if milestoneID == "" {
			return bots.Room{}, errCard("rooms.milestone needs milestoneId")
		}
		if err := validMilestoneTitle(title); err != nil {
			return bots.Room{}, err
		}
		var out bots.Room
		err := a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
			j := slices.IndexFunc(list[i].Milestones, func(m bots.Milestone) bool { return m.ID == milestoneID })
			if j < 0 {
				return nil, errCard("没有这个节点")
			}
			ms := &list[i].Milestones[j]
			if ms.State != bots.MilestoneOpen {
				return nil, errCard("等待确认或已完成的节点只有主人能动")
			}
			ms.Title = title
			list[i].SyncPause()
			out = list[i]
			return list, nil
		})
		return out, err
	case "waiting":
		if milestoneID == "" {
			return bots.Room{}, errCard("rooms.milestone needs milestoneId")
		}
		var out bots.Room
		err := a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
			j := slices.IndexFunc(list[i].Milestones, func(m bots.Milestone) bool { return m.ID == milestoneID })
			if j < 0 {
				return nil, errCard("没有这个节点")
			}
			ms := &list[i].Milestones[j]
			if ms.State != bots.MilestoneOpen {
				return nil, errCard("只有开放的节点可以由成员标成到达")
			}
			ms.State = bots.MilestoneWaiting
			ms.At = a.now()
			list[i].SyncPause()
			out = list[i]
			return list, nil
		})
		return out, err
	default:
		return bots.Room{}, errCard("未知的节点操作 %q", action)
	}
}

// ReachRoomMilestone marks a milestone waiting, pausing the group until the
// owner confirms it.
func (a *App) ReachRoomMilestone(id, milestoneID string) (bots.Room, error) {
	return a.UpdateRoomMilestone(id, milestoneID, "", bots.MilestoneWaiting)
}

// ConfirmRoomMilestone marks a waiting milestone done; other pause causes
// stay as they were.
func (a *App) ConfirmRoomMilestone(id, milestoneID string) (bots.Room, error) {
	return a.UpdateRoomMilestone(id, milestoneID, "", bots.MilestoneDone)
}

// roomCardForDispatch adds the group's goal and current rules to the card's
// Assignment body; the persisted card keeps its own body, and RulesRev is
// stored on the card so a later rules edit knows which cards are behind.
func roomCardForDispatch(c board.Card, room bots.Room) board.Card {
	if goal := strings.TrimSpace(room.Goal); goal != "" {
		c.Body += "\n\n群目标\n" + goal
	}
	if rules := strings.TrimSpace(room.Rules); rules != "" {
		c.Body += fmt.Sprintf("\n\n群约定（第 %d 版）\n%s", room.RulesRev, rules)
	}
	return c
}

// roomCards are the local cards given to a group.
func (a *App) roomCards(roomID string) []board.Card {
	var out []board.Card
	list, _ := a.Board.List()
	for _, c := range list {
		if c.Room == roomID {
			out = append(out, c)
		}
	}
	return out
}

// roomTokens totals what the group's cards spent. A card's Runs carry
// automation/direct spend, its Hand executors carry what another device
// charged it, and the scheduler task carries the same hand charges plus
// local executor spend: taking the larger of Hand and scheduler per card
// counts every token once instead of charging remote hands twice.
func (a *App) roomTokens(roomID string) int {
	db := a.savedScheduler()
	total := 0
	for _, c := range a.roomCards(roomID) {
		runTokens := 0
		for _, r := range c.Runs {
			runTokens += r.Tokens
		}
		handTokens := 0
		if c.Hand != nil {
			for _, e := range c.Hand.Executors {
				handTokens += e.Tokens
			}
		}
		schedTokens := 0
		if db != nil {
			if t, ok := db.Get(cardJob(c)); ok {
				schedTokens = t.Tokens
			}
		}
		total += runTokens + max(handTokens, schedTokens)
	}
	return total
}

// roomActiveCards counts cards of the group doing work right now: board
// states running/planning plus scheduler jobs claimed before their brain
// has moved the card's state yet.
func (a *App) roomActiveCards(roomID string) int {
	cards := a.roomCards(roomID)
	active := map[string]bool{}
	byID := map[string]board.Card{}
	for _, c := range cards {
		byID[c.ID] = c
		if !board.Terminal(c.State) && (c.State == board.Running || c.State == board.Planning) {
			active[c.ID] = true
		}
	}
	if db := a.savedScheduler(); db != nil {
		for _, t := range db.RunningTasks(cardKind) {
			if !t.Parked.IsZero() || active[t.Card] {
				continue
			}
			c, ok := byID[t.Card]
			if !ok || board.Terminal(c.State) || c.State == board.Waiting || c.State == board.AwaitingStart || c.State == board.Proposed {
				continue
			}
			active[t.Card] = true
		}
	}
	return len(active)
}

// checkRoomTokenLimit pauses a group once when its spending reaches the
// configured limit above the baseline remembered on resume (or the default
// reminder line), telling the owner once. Cards already running finish their
// turn; queued ones wait for resume.
func (a *App) checkRoomTokenLimit(roomID string) {
	a.bots.roomCost.Lock()
	defer a.bots.roomCost.Unlock()
	a.checkRoomTokenLimitLocked(roomID)
}

func (a *App) checkRoomTokenLimitLocked(roomID string) {
	room, ok, err := a.roomByID(roomID)
	if err != nil || !ok || room.PausedByTokens {
		return
	}
	_, limit := room.EffectiveLimits()
	if limit <= 0 {
		return
	}
	spent := a.roomTokens(roomID)
	if spent < room.TokenBaseline+limit {
		return
	}
	changed := false
	var out bots.Room
	err = a.mutateRoom(roomID, true, func(list []bots.Room, i int) ([]bots.Room, error) {
		if list[i].PausedByTokens {
			list[i].SyncPause()
			out = list[i]
			return list, nil
		}
		list[i].PausedByTokens = true
		list[i].SyncPause()
		out = list[i]
		changed = true
		return list, nil
	})
	if err != nil || !changed {
		return
	}
	a.boardChanged()
	a.alertWaiting(fmt.Sprintf("群「%s」花费已到 token 上限（已花 %d，上限 %d），已暂停，等你看一下", out.Name, spent, limit))
}

// RoomOverview gathers the group's state for the UI and plugins. It also
// settles a reached budget first so the view reflects the pause.
func (a *App) RoomOverview(id string) (RoomOverview, error) {
	a.checkRoomTokenLimit(id)
	room, ok, err := a.roomByID(id)
	if err != nil {
		return RoomOverview{}, err
	}
	if !ok {
		return RoomOverview{}, errors.New("没有这个群聊")
	}
	cards := a.roomCards(id)
	var ov RoomOverview
	ov.Room = room
	if room.WorkspaceID != "" {
		if w, err := a.Workspaces.Find(room.WorkspaceID); err == nil && w != nil {
			ov.WorkspaceName, ov.WorkspaceDir = w.Name, w.Dir
		}
	}
	ov.CardCounts = map[string]int{}
	for _, c := range cards {
		ov.TotalCards++
		ov.CardCounts[c.State]++
		switch c.State {
		case board.Running, board.Planning:
			ov.ActiveCards++
		case board.Queued:
			ov.QueuedCards++
		case board.Done:
			ov.DoneCards++
		case board.Waiting, board.AwaitingStart:
			ov.WaitingCards++
		}
	}
	ov.Tokens = a.roomTokens(id)
	ov.ActiveLimit, ov.TokenLimit = room.EffectiveLimits()
	var waiting []string
	if room.Paused {
		reason := room.PauseReason
		if reason == "" {
			reason = "已暂停"
		}
		waiting = append(waiting, "群已暂停："+reason)
	}
	for _, m := range room.Milestones {
		if m.State == bots.MilestoneWaiting {
			waiting = append(waiting, fmt.Sprintf("里程碑「%s」等主人确认", m.Title))
		}
	}
	if ov.QueuedCards > 0 && ov.ActiveCards >= ov.ActiveLimit {
		waiting = append(waiting, fmt.Sprintf("有 %d 张卡片排队等前面的做完", ov.QueuedCards))
	}
	ov.Waiting = waiting
	return ov, nil
}

// DeleteRoom removes a room and its messages; its bots, project and project
// folder stay. With unfinished cards it refuses unless cancel is true, in
// which case they are cancelled first (the owner chose 一并取消). The room
// is checked for a reply before any card is cancelled, so a refused delete
// changes nothing.
func (a *App) DeleteRoom(id string, cancel bool) error {
	ar, ok, err := a.roomByID(id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("没有这个群聊")
	}
	m := &a.bots.manager
	m.mu.Lock()
	busy := m.running[id]
	m.mu.Unlock()
	if busy {
		return errors.New("群成员正在回复，请先停止")
	}
	var open []board.Card
	for _, c := range a.roomCards(id) {
		if !board.Terminal(c.State) {
			open = append(open, c)
		}
	}
	if len(open) > 0 && !cancel {
		return fmt.Errorf("群「%s」还有 %d 张未结束的卡片，请先停下或选择一并取消", ar.Name, len(open))
	}
	if cancel {
		for _, c := range open {
			if _, err := a.applyCardAction(context.Background(), mesh.CardUpdateRequest{ID: c.ID, Action: "cancel"}); err != nil {
				if now, gerr := a.homeCardGet(c.ID); gerr == nil && board.Terminal(now.State) {
					continue
				}
				return err
			}
		}
	}
	return a.changeRoom(id, func(list []bots.Room, i int) ([]bots.Room, error) {
		return slices.Delete(list, i, i+1), nil
	})
}

// indexInRoom reports whether Index is a member of the group the card
// was given in: then a card the group cannot settle goes to her first.
func (a *App) indexInRoom(roomID string) bool {
	if roomID == "" {
		return false
	}
	room, ok, err := a.roomByID(roomID)
	return err == nil && ok && room.HasMember(bots.IndexID)
}

// checkGroupCardTarget is the group check createCard does again right before
// storing the card, so a delete or member removal meanwhile refuses it.
func (a *App) checkGroupCardTarget(roomID, assignee string) (bots.Room, error) {
	room, ok, err := a.roomByID(roomID)
	if err != nil {
		return bots.Room{}, err
	}
	if !ok {
		return bots.Room{}, errCard("没有这个群聊")
	}
	if !room.HasMember(assignee) {
		return bots.Room{}, errCard("「%s」不是群「%s」的成员，不能接群里的卡片", assignee, room.Name)
	}
	if strings.TrimSpace(room.Goal) == "" {
		return bots.Room{}, errCard("群「%s」还没有目标，请先给群设置目标再派卡片", room.Name)
	}
	return room, nil
}

// RoomGet serves sidecar rooms.get: by must be a member of the group.
func (s botsService) RoomGet(_ context.Context, _ string, by, id string) (any, error) {
	room, err := s.a.roomMemberFor(by, id)
	if err != nil {
		return nil, err
	}
	ov, err := s.a.RoomOverview(room.ID)
	if err != nil {
		return nil, err
	}
	room, _ = s.a.GetRoom(room.ID)
	return map[string]any{"room": room, "overview": ov}, nil
}

// RoomMilestone serves sidecar rooms.milestone: by must be a member. Members
// may add a milestone, rename an open one, or mark an open one waiting;
// waiting/done nodes and all states are the owner's to change.
func (s botsService) RoomMilestone(_ context.Context, _ string, q sidecar.RoomMilestoneRequest) (any, error) {
	room, err := s.a.roomMemberFor(q.By, q.RoomID)
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(q.Action))
	room, err = s.a.memberMilestone(room.ID, q.MilestoneID, action, q.Title)
	if err != nil {
		return nil, err
	}
	var ms bots.Milestone
	if action == "add" && len(room.Milestones) > 0 {
		ms = room.Milestones[len(room.Milestones)-1]
	} else {
		for _, m := range room.Milestones {
			if m.ID == q.MilestoneID {
				ms = m
				break
			}
		}
	}
	return map[string]any{"room": room, "milestone": ms}, nil
}
