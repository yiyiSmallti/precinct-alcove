package layers

// 撤销这一轮 and delivery (ADR 0015 第 2 期, 决定 6 and 7).

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrNothingToUndo refuses an undo when the session has no ended turn whose
// start was recorded.
var ErrNothingToUndo = errors.New("这个会话没有可以撤销的一轮")

// ErrTurnRunning refuses an undo while a turn is under way.
var ErrTurnRunning = errors.New("这一轮还没结束，结束后再撤销")

// Undone is what an undo did.
type Undone struct {
	Session Session
	// Merged says the turn had been merged back: its reverse goes back
	// into the folder by the merge back that follows.
	Merged bool
	// Paths are the files the turn changed, now as they were before it.
	Paths []string
	// Contested are the files 用会话的 wrote into the folder for a turn
	// not merged back yet that the folder changed since (or that cannot be
	// written back now): they wait on the session's conflict card.
	Contested []Conflict
}

// Undo takes the session's last ended turn back (撤销这一轮): the session
// goes on from a new branch forked at the commit the turn started from,
// mounted where the old one was; the old branch is kept until the session
// is removed. When the turn had been merged back, the new branch also
// carries the turn's reverse on top of what was merged (main's history), so
// the next merge back (决定 3) writes the reverse into the folder, and a
// file the folder changed since shows as a conflict. The caller makes sure
// no turn runs, then merges back (MergeBack) unless the session is
// delivered.
func (m *Manager) Undo(ctx context.Context, w Workspace, sid string) (Undone, error) {
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Undone{}, err
	}
	defer l.unlock()
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return Undone{}, fmt.Errorf("会话 %s 没有会话层", sid)
	}
	if err := m.ensureHome(ctx, w); err != nil {
		return Undone{}, err
	}
	c := m.cli(w)
	if err := m.ensureMounted(ctx, c, &s); err != nil {
		return Undone{}, err
	}
	if err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "撤销前"); err != nil && !errors.Is(err, ErrConflict) {
		return Undone{}, err
	}
	head, err := c.Head(ctx, s.Project, s.Branch)
	if err != nil {
		return Undone{}, err
	}
	// The turn: the last ended one. An open turn after it may only be one
	// that changed nothing and was given up (its prompt never went out): a
	// fresh one may be a prompt on its way to the executor.
	idx := -1
	for i := len(s.Turns) - 1; i >= 0; i-- {
		t := s.Turns[i]
		if t.End != "" {
			idx = i
			break
		}
		if t.Base != head || time.Since(t.At) < openTurnGrace {
			return Undone{}, ErrTurnRunning
		}
	}
	if idx < 0 || s.Turns[idx].Base == "" {
		return Undone{}, ErrNothingToUndo
	}
	t := s.Turns[idx]
	changes, err := c.Diff(ctx, s.Project, t.End, t.Base)
	if err != nil {
		return Undone{}, err
	}
	// The new branch, at the turn's start, mounted in the old one's place.
	nb := branchOf(sid, time.Now())
	if err := c.Run(ctx, nil, "branch", "fork", s.Project, nb, t.Base); err != nil {
		return Undone{}, err
	}
	old := s.Branch
	if err := m.switchBranch(ctx, c, &s, nb); err != nil {
		_ = c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", s.Project, nb)
		return Undone{}, err
	}
	m.update(w.ID, sid, func(r *Session) {
		r.Branch, r.Handle = nb, s.Handle
		r.Old = append(r.Old, old)
	})
	merged := t.Pub != ""
	var paths []string
	for _, ch := range changes {
		if ch.Type != "dir" {
			paths = append(paths, strings.TrimPrefix(ch.Path, "/"))
		}
	}
	var contested []Conflict
	if !merged {
		// What 用会话的 already wrote into the folder goes back there too.
		contested = m.restoreWritten(ctx, w, s, t)
	}
	if merged && (len(changes) > 0 || len(t.Settled) > 0) {
		if err := m.revertOnto(ctx, c, s, t, changes); err != nil {
			// Back on the old branch, the turn still recorded: nothing was
			// undone.
			if e := m.switchBranch(context.WithoutCancel(ctx), c, &s, old); e != nil {
				m.log("warn", fmt.Sprintf("going back to %s after a failed undo: %v", old, e))
			} else {
				m.update(w.ID, sid, func(r *Session) {
					r.Branch, r.Handle = old, s.Handle
					r.Old = r.Old[:len(r.Old)-1]
				})
				_ = c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", s.Project, nb)
			}
			return Undone{}, fmt.Errorf("写撤销这一轮的反向改动：%w", err)
		}
	}
	m.update(w.ID, sid, func(r *Session) {
		r.Turns = r.Turns[:min(idx, len(r.Turns))]
		pending := false
		for _, x := range r.Turns {
			if x.End != "" && x.Pub == "" {
				pending = true
			}
		}
		if r.Deliver || merged || !pending {
			// Nothing of the earlier turns waits: what is left to merge
			// back (the reverse) is the merge back's to say.
			r.State, r.Conflicts, r.Err, r.Holder, r.Merged, r.Files = StateActive, nil, "", "", 0, nil
		}
		if len(contested) > 0 {
			r.State, r.Conflicts = StateConflict, append(r.Conflicts, contested...)
		}
	})
	out, _ := m.Get(w.ID, sid)
	return Undone{Session: out, Merged: merged, Paths: paths, Contested: contested}, nil
}

// restoreWritten puts back into the folder what the files 用会话的 wrote
// there for turn t (not merged back) held until then. A file the folder changed since,
// or one that cannot be written now (no write permission, a symbolic link
// on its way), is left as it is and answered: the conflict card settles it
// (留工作区的 keeps the folder's, 用会话的 writes the turn's start). ws lock
// held.
// putBefore makes dst what the folder held before 用会话的 settled x.
func putBefore(x Settled, dst string) error {
	if x.Before == "" {
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return mirror(x.Before, dst)
}

func (m *Manager) restoreWritten(ctx context.Context, w Workspace, s Session, t Turn) []Conflict {
	var out []Conflict
	may, _ := m.mayWrite(ctx, w)
	for _, x := range t.Settled {
		if x.Choice != UseSession {
			continue
		}
		folder := filepath.Join(w.Dir, filepath.FromSlash(x.Path))
		now, _ := hashFile(folder)
		if now != x.SHA256 || !may || insideDir(w.Dir, x.Path) != nil {
			out = append(out, Conflict{Path: "/" + x.Path, Kind: "undo"})
			continue
		}
		if err := putBefore(x, folder); err != nil {
			m.log("warn", fmt.Sprintf("putting %s back after an undo: %v", x.Path, err))
			out = append(out, Conflict{Path: "/" + x.Path, Kind: "undo"})
		}
	}
	return out
}

// switchBranch mounts branch nb where the session's layer is mounted now.
// The mount's changes were committed by the caller.
func (m *Manager) switchBranch(ctx context.Context, c *CLI, s *Session, nb string) error {
	if err := c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--discard", "--force"); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if mountedAt(s.Mount) {
		_ = exec.CommandContext(ctx, "umount", "-f", s.Mount).Run()
	}
	prev := s.Branch
	s.Branch = nb
	if err := m.ensureMounted(ctx, c, s); err != nil {
		// Back on the old branch, so the session keeps its layer.
		s.Branch = prev
		if e := m.ensureMounted(context.WithoutCancel(ctx), c, s); e != nil {
			m.log("warn", fmt.Sprintf("mounting %s again after a failed undo: %v", prev, e))
		}
		return err
	}
	return nil
}

// openTurnGrace is how long a started turn that changed nothing still
// counts as running (its prompt may be on its way).
var openTurnGrace = 30 * time.Second

// revertOnto writes the reverse of a merged turn on top of what its merge
// back published. On a branch at t.Pre (the head that merge started from,
// which main's history holds), each path the turn changed becomes what the
// mount, standing on the turn's start, holds; a path a conflict card kept as
// the folder's stays, and the copy 两份都留 put beside one goes. The result
// is brought into the session's branch, and the mount refreshed: the merge
// back that follows merges it with main three ways from t.Pre, so only the
// turn's own lines go back, and a line the folder changed since is a
// conflict card.
func (m *Manager) revertOnto(ctx context.Context, c *CLI, s Session, t Turn, changes []Change) error {
	at := t.Pre
	if at == "" {
		at = t.End // recorded before Pre was
	}
	rv := fmt.Sprintf("revert-%d", time.Now().UnixNano())
	if err := c.Run(ctx, nil, "branch", "fork", s.Project, rv, at); err != nil {
		return err
	}
	defer c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", s.Project, rv)
	const msg = "撤销这一轮"
	kept := map[string]bool{}
	before := map[string]Settled{}
	var sides []string
	for _, x := range t.Settled {
		switch x.Choice {
		case KeepWorkspace, KeepBoth:
			kept[x.Path] = true
		case UseSession:
			// The folder had its own version, which 用会话的 replaced:
			// that one comes back, not the turn's start.
			before[x.Path] = x
		}
		if x.Side != "" {
			sides = append(sides, x.Side)
		}
	}
	src := func(rel string) string {
		if x, ok := before[rel]; ok {
			return x.Before
		}
		return filepath.Join(s.Mount, filepath.FromSlash(rel))
	}
	var gone, dirs, files []string
	for _, ch := range changes {
		rel := strings.TrimPrefix(ch.Path, "/")
		if kept[rel] {
			continue
		}
		p := src(rel)
		var info os.FileInfo
		err := os.ErrNotExist
		if p != "" {
			info, err = os.Lstat(p)
		}
		switch {
		case err != nil:
			gone = append(gone, rel)
		case info.IsDir():
			dirs = append(dirs, rel)
		case info.Mode().IsRegular():
			files = append(files, rel)
		}
	}
	gone = append(gone, sides...)
	// Deepest first, so a folder goes after what is in it.
	sort.Slice(gone, func(i, j int) bool { return len(gone[i]) > len(gone[j]) })
	for _, rel := range gone {
		if err := c.Run(ctx, nil, "file", "rm", s.Project, rv, "/"+rel, "--recursive", "-m", msg); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	sort.Strings(dirs)
	for _, rel := range dirs {
		err := c.Run(ctx, nil, "file", "mkdir", s.Project, rv, "/"+rel, "-m", msg)
		if err != nil && !errors.Is(err, ErrExists) {
			// A file stands where the folder goes back.
			if e := c.Run(ctx, nil, "file", "rm", s.Project, rv, "/"+rel, "--recursive", "-m", msg); e != nil {
				return err
			}
			if err = c.Run(ctx, nil, "file", "mkdir", s.Project, rv, "/"+rel, "-m", msg); err != nil {
				return err
			}
		}
	}
	for _, rel := range files {
		src := src(rel)
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		mode := fmt.Sprintf("%04o", info.Mode().Perm())
		write := func() error {
			return c.Run(ctx, nil, "file", "write", s.Project, rv, "/"+rel, "--from", src, "--mode", mode, "-m", msg)
		}
		if err := write(); err != nil {
			// A missing folder on the way, or a folder where the file goes.
			if errors.Is(err, ErrNotFound) && filepath.Dir(rel) != "." {
				err = c.Run(ctx, nil, "file", "mkdir", s.Project, rv, "/"+filepath.ToSlash(filepath.Dir(rel)), "-m", msg)
			} else {
				err = c.Run(ctx, nil, "file", "rm", s.Project, rv, "/"+rel, "--recursive", "-m", msg)
			}
			if err != nil && !errors.Is(err, ErrExists) {
				return err
			}
			if err := write(); err != nil {
				return err
			}
		}
	}
	// The session's branch stands on the turn's start, which rv's history
	// holds: a fast-forward.
	if err := c.Run(ctx, nil, "branch", "merge", s.Project, s.Branch, rv, "-m", msg); err != nil {
		return err
	}
	if err := c.Run(ctx, nil, "workspace", "commit", s.Handle); err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	return nil
}

// Snapshot is a session's latest commit, exported whole to a folder of its
// own: what its owner plugin delivers (ADR 0015 决定 7).
type Snapshot struct {
	Commit string `json:"commit"`
	Branch string `json:"branch"`
	// Dir holds exactly the commit's files; it stays until the next
	// snapshot of the session or the session's removal.
	Dir string `json:"dir"`
}

// Snapshot commits the session's mount and exports the branch's head.
func (m *Manager) Snapshot(ctx context.Context, w Workspace, sid string) (Snapshot, error) {
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Snapshot{}, err
	}
	defer l.unlock()
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return Snapshot{}, fmt.Errorf("会话 %s 没有会话层", sid)
	}
	if err := m.ensureHome(ctx, w); err != nil {
		return Snapshot{}, err
	}
	c := m.cli(w)
	err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "交付")
	if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
		return Snapshot{}, err
	}
	head, err := c.Head(ctx, s.Project, s.Branch)
	if err != nil {
		return Snapshot{}, err
	}
	name := fmt.Sprintf("%s-%x", short("x", sid), time.Now().UnixNano())
	dir := filepath.Join(m.exportsDir(w), name)
	m.removeExports(w, sid, "")
	if err := os.MkdirAll(m.exportsDir(w), 0o700); err != nil {
		return Snapshot{}, err
	}
	if err := c.Run(ctx, nil, "project", "export", s.Project, dir, "--branch", s.Branch, "--at", head); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Commit: head, Branch: s.Branch, Dir: dir}, nil
}

// exportsDir holds the snapshots of w's sessions; an org workspace's are
// under its mount folder, so a purge removes them with it.
func (m *Manager) exportsDir(w Workspace) string {
	if w.Org {
		return filepath.Join(m.OrgMounts(w.ID), ".exports")
	}
	return filepath.Join(m.DataDir, "layers-exports")
}

// keptDir holds what 用会话的 replaced in the folder, per session.
func (m *Manager) keptDir(w Workspace, sid string) string {
	return filepath.Join(m.exportsDir(w), short("k", sid))
}

// removeExports deletes the session's snapshots but keep.
func (m *Manager) removeExports(w Workspace, sid, keep string) {
	ents, err := os.ReadDir(m.exportsDir(w))
	if err != nil {
		return
	}
	prefix := short("x", sid) + "-"
	for _, e := range ents {
		p := filepath.Join(m.exportsDir(w), e.Name())
		if !strings.HasPrefix(e.Name(), prefix) || p == keep {
			continue
		}
		// An export keeps the files' modes: read-only folders are made
		// writable first so they can go.
		filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(q, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(p); err != nil {
			m.log("warn", fmt.Sprintf("removing the snapshot %s: %v", p, err))
		}
	}
}
