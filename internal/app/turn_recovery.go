package app

import (
	"context"
	"encoding/json"
	"errors"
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
	Confirm                                                    bool
	Reset                                                      time.Time `json:",omitzero"`
	NetworkFailures                                            int
}

func NewRecoveryTurn(ws, dir, owner string, t tasks.Task) RecoveryTurn {
	r := RecoveryTurn{Workspace: ws, Session: t.ID, Kind: t.RuntimeKind(), Permission: t.Permission, Dir: dir, Owner: owner}
	if t.Worktree != nil {
		r.Worktree = t.Worktree.Path
	}
	return r
}

func (r RecoveryTurn) Matches(current RecoveryTurn) bool {
	r.Reset, r.Confirm, r.NetworkFailures = time.Time{}, false, 0
	return r == current
}

// RecoveryStore is owned by the desktop event loop. It is separate from
// children.json: reaping an orphan must not erase the interrupted turn.
type RecoveryStore struct {
	dir                       string
	Turns                     map[string]RecoveryTurn
	ManualResume, ManualLimit bool
}

func (a *App) LoadRecovery() (*RecoveryStore, error) {
	s := &RecoveryStore{dir: a.Layout.HostState()}
	if err := fsutil.ReadJSON(filepath.Join(s.dir, "recovery-settings.json"), s); err != nil {
		return nil, err
	}
	s.Turns = nil
	if err := fsutil.ReadJSON(filepath.Join(s.dir, "interrupted-turns.json"), &s.Turns); err != nil {
		return nil, err
	}
	if s.Turns == nil {
		s.Turns = make(map[string]RecoveryTurn)
	}
	return s, nil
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

// Revalidate the local identity and use a fresh policy check, including
// layer selection. Never fall back to starting a new conversation.
func (a *App) ReopenTurn(ctx context.Context, r RecoveryTurn) (*alrt.Process, error) {
	w, err := a.Workspaces.Find(r.Workspace)
	if err != nil {
		return nil, err
	}
	t, ok := a.Tasks.Get(r.Workspace, r.Session)
	if !ok || !a.ManagedTask(t) || !r.Matches(NewRecoveryTurn(w.ID, w.Dir, w.OwnerName(), t)) || a.TaskQueued(w.ID, t.ID) {
		return nil, errors.New("任务、执行者或权限已变化，请检查后手动继续")
	}
	p, err := a.OpenTaskRuntime(ctx, w.ID, &t)
	if err != nil {
		return nil, err
	}
	if p.Spec.Mode == "native" {
		return nil, errors.New("执行者已切换为本机模式")
	}
	for _, sid := range p.Running() {
		if sid == r.Session {
			return nil, errors.New("原会话已在运行")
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
