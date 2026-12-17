package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// RecoveryTurn is a continuation of an existing session, never a copy of
// its prompt, credentials, launch environment or tool arguments.
type RecoveryTurn struct {
	Workspace, Session, Kind, Permission, Dir, Owner, Worktree string
	// Confirm asks the user first: a step that may have had an effect was
	// cut off before its result came.
	Confirm bool
	// Reset is when the usage limit the turn stopped on lifts.
	Reset time.Time `json:",omitzero"`
	// Approved is the user's word to go on once Reset has come.
	Approved bool `json:",omitempty"`
	// Continuations in a row that ended the same way. A turn that then
	// worked for a while starts them over.
	NetworkFailures int
	LimitFailures   int `json:",omitempty"`
	Crashes         int `json:",omitempty"`
}

func NewRecoveryTurn(ws, dir, owner string, t tasks.Task) RecoveryTurn {
	r := RecoveryTurn{Workspace: ws, Session: t.ID, Kind: t.RuntimeKind(), Permission: t.Permission, Dir: dir, Owner: owner}
	if t.Worktree != nil {
		r.Worktree = t.Worktree.Path
	}
	return r
}

func (r RecoveryTurn) Matches(current RecoveryTurn) bool {
	return r.identity() == current.identity()
}

func (r RecoveryTurn) identity() RecoveryTurn {
	return RecoveryTurn{Workspace: r.Workspace, Session: r.Session, Kind: r.Kind, Permission: r.Permission, Dir: r.Dir, Owner: r.Owner, Worktree: r.Worktree}
}

// Rebase is r for the same session as the task is set up now.
func (r RecoveryTurn) Rebase(current RecoveryTurn) RecoveryTurn {
	current.Confirm, current.Reset, current.Approved = r.Confirm, r.Reset, r.Approved
	current.NetworkFailures, current.LimitFailures, current.Crashes = r.NetworkFailures, r.LimitFailures, r.Crashes
	return current
}

// RecoveryStore is owned by the desktop event loop. It is separate from
// children.json: reaping an orphan must not erase the interrupted turn.
type RecoveryStore struct {
	dir                       string
	Turns                     map[string]RecoveryTurn
	ManualResume, ManualLimit bool
	// Damaged says which files could not be read and were set aside.
	Damaged string `json:"-"`
}

func (a *App) LoadRecovery() (*RecoveryStore, error) {
	s := &RecoveryStore{dir: a.Layout.HostState()}
	var set struct{ ManualResume, ManualLimit bool }
	damaged, err := readOrSetAside(filepath.Join(s.dir, "recovery-settings.json"), &set)
	if err != nil {
		return nil, err
	}
	s.ManualResume, s.ManualLimit = set.ManualResume, set.ManualLimit
	if damaged {
		// The user may have turned these off: never turn them on again.
		if err := s.Configure(true, true); err != nil {
			return nil, err
		}
		s.Damaged = "回合恢复设置已损坏，原文件已另存，自动继续已关闭，可在「设置 → 执行者」重新打开。"
	}
	damaged, err = readOrSetAside(filepath.Join(s.dir, "interrupted-turns.json"), &s.Turns)
	if err != nil {
		return nil, err
	}
	if damaged {
		s.Turns = nil
		s.Damaged += "中断回合的记录已损坏，原文件已另存，请打开上次未完成的任务手动继续。"
	}
	if s.Turns == nil {
		s.Turns = make(map[string]RecoveryTurn)
	}
	return s, nil
}

// readOrSetAside reads path into v. A damaged file is renamed to
// <name>.corrupt, for one bad write must not turn recovery off for good.
func readOrSetAside(path string, v any) (damaged bool, err error) {
	err = fsutil.ReadJSON(path, v)
	var unread *os.PathError
	if err == nil || errors.As(err, &unread) {
		return false, err // not damaged, or not readable at all
	}
	return true, os.Rename(path, path+".corrupt")
}

func (s *RecoveryStore) Configure(manualResume, manualLimit bool) error {
	path := filepath.Join(s.dir, "recovery-settings.json")
	obj := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &obj); err != nil {
			return err
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	obj["ManualResume"], _ = json.Marshal(manualResume)
	obj["ManualLimit"], _ = json.Marshal(manualLimit)
	if err := fsutil.WriteJSON(path, obj, 0600); err != nil {
		return err
	}
	s.ManualResume, s.ManualLimit = manualResume, manualLimit
	return nil
}

func (s *RecoveryStore) Record(r RecoveryTurn, keep bool) error {
	key := r.Workspace + "\x00" + r.Session
	old, ok := s.Turns[key]
	if keep == ok && (!keep || old == r) {
		return nil
	}
	if keep {
		s.Turns[key] = r
	} else {
		delete(s.Turns, key)
	}
	if err := fsutil.WriteJSON(filepath.Join(s.dir, "interrupted-turns.json"), s.Turns, 0600); err != nil {
		if ok {
			s.Turns[key] = old
		} else {
			delete(s.Turns, key)
		}
		return err
	}
	return nil
}

func (a *App) ManagedTask(t tasks.Task) bool {
	if t.Source != "" || t.IsTerminal() || t.HandedTo != "" || t.HeldBy != "" {
		return false
	}
	if t.RuntimeKind() == alrt.KindIndex {
		return true
	}
	provider, ok := a.Runtimes.Provider(t.RuntimeKind())
	return ok && provider.Mode != "native"
}

// AwaitsProvider reports whether t's executor is not registered, so whether
// Alcove manages it is not known yet: its plugin may still be starting.
func (a *App) AwaitsProvider(t tasks.Task) bool {
	if t.Source != "" || t.IsTerminal() || t.RuntimeKind() == alrt.KindIndex {
		return false
	}
	_, ok := a.Runtimes.Provider(t.RuntimeKind())
	return !ok
}

// RecoveryAlert tells the user, here and on their other devices, about a
// turn waiting on them.
func (a *App) RecoveryAlert(session, message string) { a.alertAbout("", session, message) }

// ErrTurnChanged is a turn that must not be continued by itself: trying
// again would not help.
var ErrTurnChanged = errors.New("任务、执行者或权限已变化，请检查后手动继续")

// Revalidate the local identity and use a fresh policy check, including
// layer selection. Never fall back to starting a new conversation.
func (a *App) ReopenTurn(ctx context.Context, r RecoveryTurn) (*alrt.Process, error) {
	w, err := a.Workspaces.Find(r.Workspace)
	if err != nil {
		return nil, err
	}
	t, ok := a.Tasks.Get(r.Workspace, r.Session)
	if !ok || !a.ManagedTask(t) || !r.Matches(NewRecoveryTurn(w.ID, w.Dir, w.OwnerName(), t)) || a.TaskQueued(w.ID, t.ID) {
		return nil, ErrTurnChanged
	}
	p, err := a.OpenTaskRuntime(ctx, w.ID, &t)
	if err != nil {
		return nil, err
	}
	if p.Spec.Mode == "native" {
		return nil, fmt.Errorf("执行者已切换为本机模式，%w", ErrTurnChanged)
	}
	for _, sid := range p.Running() {
		if sid == r.Session {
			return nil, fmt.Errorf("原会话已在运行，%w", ErrTurnChanged)
		}
	}
	err = p.Resume(ctx, r.Session)
	p.CatchUp(ctx)
	return p, err
}

// NetworkUp is a passive hint only. A live interface does not prove the
// model endpoint is reachable; the resumed turn still has a retry budget.
func NetworkUp() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}
