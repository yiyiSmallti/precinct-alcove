package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// CanRemoveBot limits contact deletion to the owner's bots on this device.
// RemoveBot rechecks the stored definition, even if a window has stale data.
func (a *App) CanRemoveBot(home, source string) bool {
	return a != nil && home != "" && home == a.Identity.ID && (source == bots.SourceSelf || source == bots.SourceImported)
}

// Deletion needs exclusive access from before the definition check until
// after registry notification. Readers include the whole read-to-delivery
// interval: a pump may already have a copy of queued messages in memory.
func (a *App) botLifecycle(id string) *sync.RWMutex {
	lock, _ := a.bots.lifecycle.LoadOrStore(id, new(sync.RWMutex))
	return lock.(*sync.RWMutex)
}

func (a *App) useBot(id string) func() {
	lock := a.botLifecycle(id)
	lock.RLock()
	return lock.RUnlock
}

// botRemovalWait bounds how long deletion waits for a read-to-delivery
// interval already under way. A caller that is itself inside one of those
// intervals cannot make progress, so it gets the busy error once the wait
// runs out instead of deadlocking.
const botRemovalWait = time.Second

func (a *App) lockBotForRemoval(id string) (func(), error) {
	lock := a.botLifecycle(id)
	if lock.TryLock() {
		return lock.Unlock, nil
	}
	deadline := time.Now().Add(botRemovalWait)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
		if lock.TryLock() {
			return lock.Unlock, nil
		}
	}
	return nil, errors.New("助手正在处理消息或变更，请稍后再删除")
}

func (a *App) forQueuedMessages(id string, deliver func(bots.Message)) {
	defer a.useBot(id)()
	conv, err := a.conversation(a.Identity.ID, id)
	if err != nil {
		return
	}
	for _, m := range conv.Messages {
		if m.From == "me" && m.Status == "queued" {
			deliver(m)
		}
	}
}

func (a *App) removeBotData(b bots.Bot, wipe bool) error {
	m := &a.bots.manager
	m.mu.Lock()
	patrolling := m.running[patrolKey(b.ID)]
	m.mu.Unlock()
	if patrolling {
		return errors.New("助手正在巡视，请稍后再删除")
	}
	// An idle brain can otherwise be reused by directory, including its
	// previous model. Leave an active turn alone and let the owner retry.
	if a.Runtimes != nil {
		for _, k := range a.Runtimes.Keys() {
			if k.Worktree != "" || filepath.Clean(k.Cwd) != filepath.Clean(b.Dir) {
				continue
			}
			if p := a.Runtimes.Get(k); p != nil && (p.Busy() || p.Held()) {
				return errors.New("助手正在运行，请等任务结束后再删除")
			}
			if err := a.Runtimes.Stop(k); err != nil {
				return err
			}
		}
	}
	done, undo, err := a.retireBotWork(b.ID)
	if err != nil {
		return err
	}
	err = a.Chats.RemoveContact(b.Home, b.ID, wipe, func() error {
		a.mu.Lock()
		defer a.mu.Unlock()
		original, err := a.detachBotModel(b.ID)
		if err != nil {
			return err
		}
		if err := a.Bots.Remove(b.ID, wipe); err != nil {
			if original != nil {
				return errors.Join(err, fsutil.WriteFile(a.Layout.Settings(), original, 0600))
			}
			return err
		}
		return nil
	})
	if err != nil {
		return errors.Join(err, undo())
	}
	done()
	a.dropBotDraft(b.ID)
	return nil
}

// Caller holds a.mu, as in SaveSettings. Patch only bots.models[id] so
// fields from a newer client and other bots' choices survive unchanged.
func (a *App) detachBotModel(id string) ([]byte, error) {
	path := a.Layout.Settings()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type object = map[string]json.RawMessage
	var root, cfg, models object
	if err := json.Unmarshal(raw, &root); err != nil || root["bots"] == nil {
		return nil, err
	}
	if err := json.Unmarshal(root["bots"], &cfg); err != nil || cfg["models"] == nil {
		return nil, err
	}
	if err := json.Unmarshal(cfg["models"], &models); err != nil || models[id] == nil {
		return nil, err
	}
	delete(models, id)
	if cfg["models"], err = json.Marshal(models); err != nil {
		return nil, err
	}
	if root["bots"], err = json.Marshal(cfg); err != nil {
		return nil, err
	}
	if err := fsutil.WriteFile(path+".before-bot-removal.bak", raw, 0600); err != nil {
		return nil, err
	}
	if err := fsutil.WriteJSON(path, root, 0600); err != nil {
		return nil, err
	}
	return raw, nil
}
