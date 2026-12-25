package app

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const whyBotRemoved = "助手已删除"

func (a *App) removedBotsPath() string { return filepath.Join(a.contactsDir(), "removed.json") }
func (a *App) botSchedulesPath() string {
	return filepath.Join(a.Layout.Root, "board", "schedule.json")
}

// retireBotWork ends what is addressed to bot id by its ID alone, so a
// bot imported later under the same ID gets none of it: unfinished cards,
// the schedules' clocks, and (by the time kept in removed.json) what other
// devices still hold in their outboxes. done tells the brain and the
// devices working on the cards; undo puts everything back.
func (a *App) retireBotWork(id string) (done func(), undo func() error, err error) {
	removed := map[string]time.Time{}
	a.bots.mu.Lock()
	defer a.bots.mu.Unlock()
	if err := fsutil.ReadJSON(a.removedBotsPath(), &removed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	if removed == nil {
		removed = map[string]time.Time{}
	}
	oldRemoved, oldFired := maps.Clone(removed), maps.Clone(a.bots.fired)
	removed[id] = a.now()
	if err := fsutil.WriteJSON(a.removedBotsPath(), removed, 0o600); err != nil {
		return nil, nil, err
	}
	restore := func() error {
		a.bots.fired = oldFired
		return errors.Join(fsutil.WriteJSON(a.removedBotsPath(), oldRemoved, 0o600), fsutil.WriteJSON(a.botSchedulesPath(), oldFired, 0o600))
	}
	maps.DeleteFunc(a.bots.fired, func(key string, _ time.Time) bool { return strings.HasPrefix(key, id+"#") })
	if len(a.bots.fired) != len(oldFired) {
		if err := fsutil.WriteJSON(a.botSchedulesPath(), a.bots.fired, 0o600); err != nil {
			return nil, nil, errors.Join(err, restore())
		}
	}
	cards, err := a.Board.Retire(a.Identity.ID, id, whyBotRemoved)
	if err != nil {
		return nil, nil, errors.Join(err, restore())
	}
	done = func() {
		if len(cards) == 0 {
			return
		}
		a.boardChanged()
		for _, c := range cards {
			a.stopAutomation(c.ID)
			a.handsOnCardEnd(context.Background(), c, whyBotRemoved)
			if now, err := a.Board.Get(c.ID); err == nil {
				a.cardDepsChanged(context.Background(), now)
			}
		}
		go func() {
			for _, c := range cards {
				if c.Delivered {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_ = a.Sidecars.CardStopped(ctx, c.ID, id, whyBotRemoved)
					cancel()
				}
			}
		}()
	}
	undo = func() error {
		a.bots.mu.Lock()
		defer a.bots.mu.Unlock()
		return errors.Join(a.Board.Restore(cards), restore())
	}
	return done, undo, nil
}

// beforeBotRemoval says whether something another device sent at ts was
// meant for a bot deleted here since, not for the one that has its ID now.
// Unreadable records refuse it: the sender sees why and can send it again.
func (a *App) beforeBotRemoval(id string, ts time.Time) error {
	if ts.IsZero() {
		return nil
	}
	removed := map[string]time.Time{}
	a.bots.mu.Lock()
	defer a.bots.mu.Unlock()
	if err := fsutil.ReadJSON(a.removedBotsPath(), &removed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errCard("无法读取助手的删除记录：%v", err)
	}
	if at, ok := removed[id]; ok && !ts.After(at) {
		return errCard("原来的助手已删除，这条内容没有交给同 ID 的新助手")
	}
	return nil
}

// holdListedBot keeps a bot from being deleted while its schedules fire;
// false when it was deleted after the caller listed it.
func (a *App) holdListedBot(b bots.Bot) (release func(), ok bool) {
	release = a.useBot(b.ID)
	if isOrgBot(b.ID) || b.ID == bots.IndexID {
		return release, true
	}
	if _, err := a.Bots.Get(b.ID); err != nil {
		release()
		return nil, false
	}
	return release, true
}

// cardStillDue rereads a card before the brain gets it: the copy in hand
// may be older than its bot's deletion, and a card with unfinished
// dependencies is not due yet.
func (a *App) cardStillDue(c board.Card) bool {
	now, err := a.boardFor(c.Assignee).Get(c.ID)
	if err != nil || now.Assignee != c.Assignee || board.Terminal(now.State) {
		return false
	}
	if len(now.Needs) > 0 {
		pending, bad := a.needsState(now)
		return len(pending) == 0 && len(bad) == 0
	}
	return true
}
