package layers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Limits bound the folders that get session layers; a folder past them
// runs the way it did before layers (ADR 0015 「上限与退回」). Zero is no
// bound. The defaults wait for the phase 0 measurements.
type Limits struct {
	MaxFiles int
	MaxBytes int64
}

// DefaultLimits are used until ADR 0015's phase 0 report sets the real ones.
var DefaultLimits = Limits{MaxFiles: 20000, MaxBytes: 4 << 30}

// TooBigError says a folder is past Limits.
type TooBigError struct {
	Files  int
	Bytes  int64
	Limits Limits
}

func (e *TooBigError) Error() string {
	return fmt.Sprintf("文件夹超过会话层的上限（%d 个文件、%d MiB）", e.Limits.MaxFiles, e.Limits.MaxBytes>>20)
}

// Workspace is what the manager needs of an Alcove workspace.
type Workspace struct {
	ID  string
	Dir string
	// Org marks an organization file workspace: its LayerFS root and
	// mounts are kept apart, so an org purge removes them whole.
	Org bool
	// Deliver marks a folder whose sessions are never merged back: the
	// owner plugin delivers each session's latest commit elsewhere (a file
	// Issue's proposed revision, ADR 0015 决定 7). The folder is only the
	// base the plugin pulled, recorded as main.
	Deliver bool
}

// The states a session layer shows in the task's top bar.
const (
	StateActive   = "active"   // layer open, nothing merged yet
	StateMerged   = "merged"   // the last turn's changes are in the folder
	StateWaiting  = "waiting"  // merge back waits for write permission
	StateConflict = "conflict" // the last merge back met conflicts
	StateError    = "error"    // the last merge back failed (Err says why)
)

// Session is one session's layer as Alcove records it (layers.json).
type Session struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Org       bool   `json:"org,omitempty"`
	Project   string `json:"project"`
	Branch    string `json:"branch"`
	Handle    string `json:"handle"`
	Mount     string `json:"mount"`
	State     string `json:"state"`
	Merged    int    `json:"merged,omitempty"` // files the last merge back wrote
	// Files are the paths the last merge back wrote (at most maxFiles).
	Files     []string   `json:"files,omitempty"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
	Holder    string     `json:"holder,omitempty"` // who holds write permission while waiting
	Err       string     `json:"err,omitempty"`
	// Queued orders waiting merges by when their turn ended.
	Queued int64 `json:"queued,omitempty"`
	// Deliver: the session is delivered by its owner plugin, never merged
	// back (Workspace.Deliver, fixed when the layer opens).
	Deliver bool `json:"deliver,omitempty"`
	// Turns are the session's turns, oldest first (at most maxTurns): what
	// 撤销这一轮 goes back to (ADR 0015 决定 6).
	Turns []Turn `json:"turns,omitempty"`
	// Old are the branches the session stood on before an undo: their
	// commits are kept until the session is removed.
	Old []string `json:"old,omitempty"`
	// Carried is the session whose layer this one went on from (Carry),
	// brought onto the folder's new base when it opened.
	Carried   string    `json:"carried,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Turn is one turn of a session's layer: the branch's head when it started
// (after what the folder brought in) and when it ended, and main's head once
// its changes were merged back.
type Turn struct {
	Base string `json:"base,omitempty"`
	End  string `json:"end,omitempty"`
	Pub  string `json:"pub,omitempty"`
	// Pre is the branch's head right before the merge back that published
	// the turn (End plus what its conflict cards settled): main's history
	// holds it, so a reverse written on it merges with what main gained
	// since, line by line.
	Pre string `json:"pre,omitempty"`
	// Settled are the turn's conflict cards, in the order they were
	// settled.
	Settled []Settled `json:"settled,omitempty"`
	// At is when the turn started.
	At time.Time `json:"at,omitempty"`
}

// Settled is one conflict card of a turn as the user settled it.
type Settled struct {
	Path   string `json:"path"`
	Choice string `json:"choice"`
	// SHA256 is what 用会话的 wrote into the folder ("" for a removal);
	// Before is a copy of what the folder held there until then ("" when
	// it held no file), which an undo of the turn puts back. Side is where
	// 两份都留 put the session's version.
	SHA256 string `json:"sha256,omitempty"`
	Before string `json:"before,omitempty"`
	Side   string `json:"side,omitempty"`
}

// maxTurns bounds the turns a session record keeps.
const maxTurns = 50

// Undoable reports whether the session's last ended turn can be undone.
func (s Session) Undoable() bool {
	t, ok := s.lastTurn()
	return ok && t.Base != "" && t.End != ""
}

// lastTurn is the last ended turn; an open turn after it (started, nothing
// ended yet) is passed over.
func (s Session) lastTurn() (Turn, bool) {
	for i := len(s.Turns) - 1; i >= 0; i-- {
		if s.Turns[i].End != "" {
			return s.Turns[i], true
		}
	}
	return Turn{}, false
}

// Gate says whether this device may write the workspace folder now (holds
// the write lease), and who does when it may not.
type Gate func(ctx context.Context, w Workspace) (ok bool, holder string)

// Manager keeps the session layers of one Alcove data directory.
type Manager struct {
	DataDir string
	Bin     string // layerfs
	Daemon  string // layerfs-daemon; "" leaves the home's own
	GOOS    string // "" is runtime.GOOS
	Limits  Limits
	// Gate is asked before each merge back of an org workspace; nil allows.
	Gate Gate
	// OnChange is told after a session's state changed (the UI redraws).
	OnChange func(wsID, sessionID string)
	Log      func(level, msg string)

	mu     sync.Mutex
	loaded bool
	recs   map[string]*Session // ws + "\x00" + session
	locks  map[string]*fifo    // per workspace
	homes  map[string]bool     // LayerFS roots made ready this run
	seq    int64
	carry  map[string]string // ws + "\x00" + new session: the session it goes on from
}

// Carry makes the layer session sid of workspace wsID opens (when it has
// none yet) go on from session from's layer: from's latest commit with the
// folder's new base brought in (ADR 0015 决定 7, a file Issue redone on a new
// base). A conflict between them, or from's layer gone, opens a fresh one.
func (m *Manager) Carry(wsID, sid, from string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.carry == nil {
		m.carry = map[string]string{}
	}
	m.carry[key(wsID, sid)] = from
}

func (m *Manager) takeCarry(wsID, sid string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	from := m.carry[key(wsID, sid)]
	delete(m.carry, key(wsID, sid))
	return from
}

// Carrying is how Open went with a Carry: Carried says the layer went on from
// From; else Why says why it started from the folder.
type Carrying struct {
	From      string
	Carried   bool
	Why       string
	Conflicts []Conflict
}

// ---------- paths ----------

// PersonalRoot is the LayerFS root shared by personal non-git folders.
func (m *Manager) PersonalRoot() string { return filepath.Join(m.DataDir, "layerfs") }

// OrgRoot is an org workspace's own LayerFS root.
func (m *Manager) OrgRoot(wsID string) string {
	return filepath.Join(m.DataDir, "layerfs-org", wsID)
}

// OrgMounts holds an org workspace's session mounts.
func (m *Manager) OrgMounts(wsID string) string {
	return filepath.Join(m.DataDir, "layers-org", wsID)
}

func (m *Manager) root(w Workspace) string {
	if w.Org {
		return m.OrgRoot(w.ID)
	}
	return m.PersonalRoot()
}

func (m *Manager) cli(w Workspace) *CLI { return &CLI{Bin: m.Bin, Root: m.root(w)} }

func (m *Manager) mountPath(w Workspace, sid string) string {
	if w.Org {
		return filepath.Join(m.OrgMounts(w.ID), sid)
	}
	return filepath.Join(m.DataDir, "layers", sid)
}

func (m *Manager) manifestPath(w Workspace) string {
	if w.Org {
		return filepath.Join(m.OrgRoot(w.ID), "alcove", "manifest.json")
	}
	return filepath.Join(m.PersonalRoot(), "alcove", "manifests", w.ID+".json")
}

func (m *Manager) recordsPath() string { return filepath.Join(m.DataDir, "layers.json") }

func short(prefix, s string) string {
	sum := sha256.Sum256([]byte(s))
	return prefix + hex.EncodeToString(sum[:8])
}

// projectOf is the workspace's LayerFS Project. Each personal folder has
// its own Store in the shared personal root: `store compact` refuses while
// any Workspace of its Store is mounted (phase 0), so one folder's sessions
// do not hold back another's cleanup.
func projectOf(w Workspace) string {
	if w.Org {
		return "org/ws"
	}
	return short("p", w.ID) + "/ws"
}

func storeOf(project string) string { s, _, _ := strings.Cut(project, "/"); return s }

// branchOf names a session's Branch (and its Workspace): unique per
// opening, since a removed Branch's name stays taken until compaction.
func branchOf(sid string, at time.Time) string {
	return fmt.Sprintf("%s-%x", short("s", sid), at.UnixNano())
}

// ---------- availability ----------

// Unavailable says why a workspace runs without session layers; "" means
// it can have them. git repositories are the caller's to exclude.
func (m *Manager) Unavailable(w Workspace) string {
	goos := m.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	switch {
	case goos == "windows":
		return "Windows 上暂不支持会话层"
	case m.Bin == "":
		return "没有找到 LayerFS（layerfs），会话层不可用"
	}
	if _, err := os.Stat(m.Bin); err != nil {
		return "LayerFS 起不来：" + err.Error()
	}
	return ""
}

// ---------- records ----------

func key(ws, sid string) string { return ws + "\x00" + sid }

// loadLocked reads layers.json once; m.mu held.
func (m *Manager) loadLocked() {
	if m.loaded {
		return
	}
	m.loaded = true
	m.recs = map[string]*Session{}
	var list []*Session
	if raw, err := os.ReadFile(m.recordsPath()); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	for _, s := range list {
		m.recs[key(s.Workspace, s.ID)] = s
		m.seq = max(m.seq, s.Queued)
	}
}

func (m *Manager) saveLocked() error {
	list := make([]*Session, 0, len(m.recs))
	for _, s := range m.recs {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Workspace+list[i].ID < list[j].Workspace+list[j].ID })
	return writeJSON(m.recordsPath(), list)
}

// Get is a copy of the session's record.
func (m *Manager) Get(wsID, sid string) (Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	s := m.recs[key(wsID, sid)]
	if s == nil {
		return Session{}, false
	}
	c := *s
	c.Conflicts = append([]Conflict(nil), s.Conflicts...)
	c.Turns = append([]Turn(nil), s.Turns...)
	for i := range c.Turns {
		c.Turns[i].Settled = append([]Settled(nil), c.Turns[i].Settled...)
	}
	c.Old = append([]string(nil), s.Old...)
	return c, true
}

// List is every session of a workspace ("" for all).
func (m *Manager) List(wsID string) []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	var out []Session
	for _, s := range m.recs {
		if wsID == "" || s.Workspace == wsID {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) update(wsID, sid string, f func(s *Session)) {
	m.mu.Lock()
	m.loadLocked()
	s := m.recs[key(wsID, sid)]
	if s != nil {
		f(s)
		s.UpdatedAt = time.Now().UTC()
		if err := m.saveLocked(); err != nil {
			m.log("warn", "saving layers.json: "+err.Error())
		}
	}
	m.mu.Unlock()
	if s != nil && m.OnChange != nil {
		m.OnChange(wsID, sid)
	}
}

func (m *Manager) log(level, msg string) {
	if m.Log != nil {
		m.Log(level, msg)
	}
}

// ---------- the per-workspace merge lock ----------

// fifo is a lock taken in the order it was asked for: merges of one
// workspace go one by one, in the order their turns ended (ADR 0015 决定 3).
type fifo struct {
	mu      sync.Mutex
	held    bool
	waiters []chan struct{}
}

func (f *fifo) lock(ctx context.Context) error {
	f.mu.Lock()
	if !f.held {
		f.held = true
		f.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	f.waiters = append(f.waiters, ch)
	f.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		f.mu.Lock()
		for i, w := range f.waiters {
			if w == ch {
				f.waiters = append(f.waiters[:i], f.waiters[i+1:]...)
				f.mu.Unlock()
				return ctx.Err()
			}
		}
		f.mu.Unlock()
		// Handed over as ctx ended: pass it on.
		f.unlock()
		return ctx.Err()
	}
}

func (f *fifo) unlock() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.waiters) == 0 {
		f.held = false
		return
	}
	next := f.waiters[0]
	f.waiters = f.waiters[1:]
	close(next) // stays held, now by next
}

func (m *Manager) wsLock(wsID string) *fifo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.locks == nil {
		m.locks = map[string]*fifo{}
	}
	if m.locks[wsID] == nil {
		m.locks[wsID] = &fifo{}
	}
	return m.locks[wsID]
}

// ---------- the home, the project and main ----------

// ensureHome makes the LayerFS root ready once per run: the home, the
// daemon this Alcove ships, the Store.
func (m *Manager) ensureHome(ctx context.Context, w Workspace) error {
	root := m.root(w)
	hk := root + "\x00" + storeOf(projectOf(w))
	m.mu.Lock()
	ready := m.homes[hk]
	m.mu.Unlock()
	if ready {
		return nil
	}
	c := m.cli(w)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := c.Run(ctx, nil, "home", "init"); err != nil {
		return err
	}
	if m.Daemon != "" {
		// Refused InUse while the host has mounts (a restart with layers
		// still mounted): the daemon it runs was set by an earlier run.
		if err := c.Run(ctx, nil, "machine", "update", hostMachine(), "--daemon", m.Daemon); err != nil && !errors.Is(err, ErrInUse) {
			return err
		}
	}
	store := storeOf(projectOf(w))
	if err := c.Run(ctx, nil, "store", "create", store); err != nil && !errors.Is(err, ErrExists) {
		return err
	}
	m.mu.Lock()
	if m.homes == nil {
		m.homes = map[string]bool{}
	}
	m.homes[hk] = true
	m.mu.Unlock()
	return nil
}

func hostMachine() string {
	if runtime.GOOS == "linux" {
		return "linux-host"
	}
	return "macos-host"
}

// recordMain brings `main` up to the folder: imported whole the first time
// (project init), afterwards only the files that changed since the last
// record go into a branch published as main's next layer. It answers main's
// head and the manifest main now matches. ws lock held.
func (m *Manager) recordMain(ctx context.Context, w Workspace) (string, Manifest, error) {
	c := m.cli(w)
	project := projectOf(w)
	mpath := m.manifestPath(w)
	prev, err := loadManifest(mpath)
	if err != nil {
		return "", nil, err
	}
	head, err := c.Head(ctx, project, "main")
	if errors.Is(err, ErrNotFound) {
		prev = nil
	} else if err != nil {
		return "", nil, err
	}
	cur, err := Scan(w.Dir, prev, m.limits())
	if err != nil {
		return "", nil, err
	}
	if prev == nil {
		// First layer: import the folder. A project left by an earlier,
		// interrupted import is deleted first.
		_ = c.Run(ctx, nil, "project", "delete", project)
		var init Commit
		if err := c.Run(ctx, &init, "project", "init", project, w.Dir); err != nil {
			return "", nil, err
		}
		// Files changed during the import are caught by the next record:
		// the manifest is the scan made before it.
		return init.Commit, cur, saveManifest(mpath, cur)
	}
	d := Compare(prev, cur)
	if d.Empty() {
		return head, prev, nil
	}
	// A removed Branch's name stays taken until compaction: each record
	// forks a fresh one.
	ing := fmt.Sprintf("ingest-%d", time.Now().UnixNano())
	if err := c.Run(ctx, nil, "branch", "fork", project, ing, "main"); err != nil {
		return "", nil, err
	}
	defer c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", project, ing)
	// Removals first: a file replaced by a folder of the same name makes
	// way for the folder's files.
	for _, p := range d.Removed {
		if err := c.Run(ctx, nil, "file", "rm", project, ing, "/"+p, "-m", "工作区文件夹"); err != nil && !errors.Is(err, ErrNotFound) {
			return "", nil, err
		}
	}
	for _, p := range d.Written {
		src := filepath.Join(w.Dir, filepath.FromSlash(p))
		if _, err := os.Stat(src); err != nil {
			continue // gone since the scan: the next record removes it
		}
		mode := fmt.Sprintf("%04o", cur[p].Mode)
		write := func() error {
			return c.Run(ctx, nil, "file", "write", project, ing, "/"+p, "--from", src, "--mode", mode, "-m", "工作区文件夹")
		}
		err := write()
		switch {
		case err == nil:
		case errors.Is(err, ErrNotFound) && path.Dir(p) != ".":
			// A new folder: made first, with its missing parents.
			if err = c.Run(ctx, nil, "file", "mkdir", project, ing, "/"+path.Dir(p), "-m", "工作区文件夹"); err == nil || errors.Is(err, ErrExists) {
				err = write()
			}
		case underDir(prev, p):
			// A folder replaced by a file of the same name: main still
			// has the (now empty) folder there.
			if err = c.Run(ctx, nil, "file", "rm", project, ing, "/"+p, "--recursive", "-m", "工作区文件夹"); err == nil || errors.Is(err, ErrNotFound) {
				err = write()
			}
		}
		if err != nil {
			return "", nil, err
		}
	}
	var pub Commit
	if err := c.Run(ctx, &pub, "branch", "publish", project, ing, "--expected", head); err != nil {
		return "", nil, err
	}
	return pub.Commit, cur, saveManifest(mpath, cur)
}

// underDir reports whether man has files under the folder rel.
func underDir(man Manifest, rel string) bool {
	for k := range man {
		if strings.HasPrefix(k, rel+"/") {
			return true
		}
	}
	return false
}

func (m *Manager) limits() Limits {
	if m.Limits == (Limits{}) {
		return DefaultLimits
	}
	return m.Limits
}

// ---------- lifecycle ----------

// Open gives session sid of w its layer: its branch forked from main (with
// the folder recorded first) and mounted at its own folder, which is the
// session's working directory. An existing layer is mounted again when it
// is not (after a restart that lost the mount). A new layer asked to go on
// from another session's (Carry) says how that went (nil when none was
// asked).
func (m *Manager) Open(ctx context.Context, w Workspace, sid string) (Session, *Carrying, error) {
	if why := m.Unavailable(w); why != "" {
		return Session{}, nil, errors.New(why)
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Session{}, nil, err
	}
	defer l.unlock()
	if err := m.ensureHome(ctx, w); err != nil {
		return Session{}, nil, err
	}
	c := m.cli(w)
	project := projectOf(w)
	s, ok := m.Get(w.ID, sid)
	from := m.takeCarry(w.ID, sid)
	var carrying *Carrying
	if !ok {
		if _, _, err := m.recordMain(ctx, w); err != nil {
			return Session{}, nil, err
		}
		s = Session{ID: sid, Workspace: w.ID, Org: w.Org, Project: project, Branch: branchOf(sid, time.Now()), Mount: m.mountPath(w, sid), State: StateActive, Deliver: w.Deliver}
		if from != "" {
			carrying = m.carryFrom(ctx, c, w, s.Branch, from)
			if carrying.Carried {
				s.Carried = from
			} else {
				// A removed Branch's name stays taken until compaction.
				s.Branch = branchOf(sid, time.Now())
			}
		}
		if s.Carried == "" {
			if err := c.Run(ctx, nil, "branch", "fork", project, s.Branch, "main"); err != nil && !errors.Is(err, ErrExists) {
				return Session{}, nil, err
			}
		}
		s.Handle = "host:" + s.Branch
		s.UpdatedAt = time.Now().UTC()
		m.mu.Lock()
		m.loadLocked()
		m.recs[key(w.ID, sid)] = &s
		err := m.saveLocked()
		m.mu.Unlock()
		if err != nil {
			return Session{}, nil, err
		}
	}
	if err := m.ensureMounted(ctx, c, &s); err != nil {
		return Session{}, nil, err
	}
	s, _ = m.Get(w.ID, sid)
	return s, carrying, nil
}

// carryFrom makes branch nb session from's latest commit with main (the
// folder's new base, just recorded) merged in. On a conflict, or with from's
// layer gone, nb is not made. ws lock held.
func (m *Manager) carryFrom(ctx context.Context, c *CLI, w Workspace, nb, from string) *Carrying {
	out := &Carrying{From: from}
	fs, ok := m.Get(w.ID, from)
	if !ok {
		out.Why = "要接着改的会话层已经不在了"
		return out
	}
	// What from's mount holds and did not commit yet goes with it.
	if err := c.Run(ctx, nil, "workspace", "commit", fs.Handle, "-m", "带到新基线前"); err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
		out.Why = err.Error()
		return out
	}
	if err := c.Run(ctx, nil, "branch", "fork", fs.Project, nb, fs.Branch); err != nil {
		out.Why = err.Error()
		return out
	}
	err := c.Run(ctx, nil, "branch", "merge", fs.Project, nb, "main", "-m", "带入新基线", "--detail")
	if err == nil {
		out.Carried = true
		return out
	}
	_ = c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", fs.Project, nb)
	if errors.Is(err, ErrConflict) {
		out.Conflicts = MergeConflicts(err)
		out.Why = "旧会话层的改动和新基线冲突"
	} else {
		out.Why = err.Error()
	}
	return out
}

// ensureMounted mounts the session's branch at its folder unless it is.
// Each mount gets a new Workspace name (s.Handle is updated and saved): a
// daemon that died keeps its names taken until another mount starts a new
// daemon (rc.2), so mounting again under the old name answers Exists.
func (m *Manager) ensureMounted(ctx context.Context, c *CLI, s *Session) error {
	if _, err := c.WorkspaceStatus(ctx, s.Handle); err == nil {
		return nil
	} else if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
		return err
	}
	// A stale NFS mount of a daemon that died is taken off first (LayerFS
	// cannot), and its record dropped where LayerFS still knows it.
	if mountedAt(s.Mount) {
		_ = exec.CommandContext(ctx, "umount", "-f", s.Mount).Run()
	}
	_ = c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--discard", "--force")
	if err := os.MkdirAll(s.Mount, 0o700); err != nil {
		return err
	}
	if ents, err := os.ReadDir(s.Mount); err == nil && len(ents) > 0 {
		return fmt.Errorf("会话层的挂载目录不是空的：%s", s.Mount)
	}
	name := fmt.Sprintf("%s-m%x", s.Branch, time.Now().UnixNano())
	if err := c.Run(ctx, nil, "workspace", "mount", s.Project, s.Branch, "--host", "--path", s.Mount, "--name", name); err != nil {
		return err
	}
	s.Handle = "host:" + name
	m.update(s.Workspace, s.ID, func(r *Session) { r.Handle = s.Handle })
	// The holders a dead daemon left block compact and branch remove
	// (phase 0): released now that a live daemon holds the branch.
	for _, r := range m.List(s.Workspace) {
		m.repairHolders(ctx, c, r)
	}
	return nil
}

// mountedAt reports whether path is a mount point (its device differs from
// its parent's).
func mountedAt(path string) bool {
	out, err := exec.Command("mount").Output()
	if err != nil {
		return false
	}
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, " on "+path+" (") || strings.Contains(line, " on "+real+" (") {
			return true
		}
	}
	return false
}

// TurnStart brings what changed in the folder since the session last saw
// it into the layer (带入). A conflicting change is left for the merge back
// at the end of the turn. A delivered session brings nothing in: its
// delivery's parent is the base its owner pulled. It then records where the
// turn starts (what 撤销这一轮 goes back to).
func (m *Manager) TurnStart(ctx context.Context, w Workspace, sid string) error {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return nil
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	if s, ok = m.Get(w.ID, sid); !ok {
		return nil // purged or removed meanwhile
	}
	if err := m.ensureHome(ctx, w); err != nil {
		return err
	}
	c := m.cli(w)
	if err := m.ensureMounted(ctx, c, &s); err != nil {
		return err
	}
	if !s.Deliver {
		if _, _, err := m.recordMain(ctx, w); err != nil {
			return err
		}
	}
	// What the session wrote outside a turn (a user's edit in the mount)
	// is committed first, so the merge sees it.
	if err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "带入前"); err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	if !s.Deliver {
		var res Commit
		err := c.Run(ctx, &res, "branch", "merge", s.Project, s.Branch, "main", "-m", "带入工作区")
		switch {
		case errors.Is(err, ErrConflict):
		case err != nil:
			return err
		case !res.Unchanged:
			// The mount shows the branch's new head after a commit.
			if err := c.Run(ctx, nil, "workspace", "commit", s.Handle); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
		}
	}
	head, err := c.Head(ctx, s.Project, s.Branch)
	if err != nil {
		return err
	}
	m.update(w.ID, sid, func(r *Session) {
		// A turn that started and never ended (its prompt never went out)
		// starts again here.
		if n := len(r.Turns); n > 0 && r.Turns[n-1].End == "" {
			r.Turns[n-1].Base, r.Turns[n-1].At = head, time.Now().UTC()
			return
		}
		r.Turns = append(r.Turns, Turn{Base: head, At: time.Now().UTC()})
		if len(r.Turns) > maxTurns {
			r.Turns = r.Turns[len(r.Turns)-maxTurns:]
		}
	})
	return nil
}

// endTurn commits the turn's changes and records where it ended. ws lock
// held. An unmounted layer (an org layer waiting for its owner's hook) is
// left as it is.
func (m *Manager) endTurn(ctx context.Context, w Workspace, s Session) error {
	if err := m.ensureHome(ctx, w); err != nil {
		return err
	}
	c := m.cli(w)
	err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "一轮结束")
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		return nil
	}
	if err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	head, err := c.Head(ctx, s.Project, s.Branch)
	if err != nil {
		return err
	}
	m.update(w.ID, s.ID, func(r *Session) {
		n := len(r.Turns)
		if n == 0 || r.Turns[n-1].End != "" {
			// A turn whose start was not recorded (before this record
			// kept turns): it ends, but cannot be undone.
			r.Turns = append(r.Turns, Turn{})
			n++
		}
		r.Turns[n-1].End = head
	})
	return nil
}

// TurnEnd commits the turn's changes (its checkpoint) and merges them back
// into the folder when this device may write it; else the merge waits for
// Flush. A delivered session's turn is only committed.
func (m *Manager) TurnEnd(ctx context.Context, w Workspace, sid string) (Session, error) {
	if _, ok := m.Get(w.ID, sid); !ok {
		return Session{}, nil
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Session{}, err
	}
	s, ok := m.Get(w.ID, sid)
	var err error
	if ok {
		err = m.endTurn(ctx, w, s)
	}
	l.unlock()
	if !ok || err != nil {
		return s, err
	}
	if s.Deliver {
		out, _ := m.Get(w.ID, sid)
		return out, nil
	}
	m.mu.Lock()
	m.seq++
	q := m.seq
	m.mu.Unlock()
	m.update(w.ID, sid, func(s *Session) { s.Queued = q })
	return m.MergeBack(ctx, w, sid)
}

// MergeBack merges the session's layer into the workspace folder (合回),
// under the workspace's merge lock, in the order of ADR 0015 决定 3:
//  1. commit the mount;
//  2. record the folder as main's next layer;
//  3. merge main into the session's branch (a conflict changes nothing and
//     is reported; the session's state becomes conflict);
//  4. write what the result changed against main into the folder, each
//     file checked first against what main recorded (a change from
//     elsewhere starts again at 2), through a temporary file and a rename;
//  5. publish the result as main.
func (m *Manager) MergeBack(ctx context.Context, w Workspace, sid string) (Session, error) {
	if _, ok := m.Get(w.ID, sid); !ok {
		return Session{}, nil
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Session{}, err
	}
	defer l.unlock()
	// A Purge or Remove that ran while this waited for the lock left no
	// record: nothing of the layer may be recreated.
	s, ok := m.Get(w.ID, sid)
	if !ok || s.Deliver {
		return s, nil
	}
	if ok, holder := m.mayWrite(ctx, w); !ok {
		m.update(w.ID, sid, func(s *Session) { s.State, s.Holder, s.Err = StateWaiting, holder, "" })
		// The checkpoint is taken even while the merge waits.
		if err := m.commitOnly(ctx, w, s); err != nil {
			return Session{}, err
		}
		out, _ := m.Get(w.ID, sid)
		return out, nil
	}
	files, conflicts, pre, err := m.mergeLocked(ctx, w, s)
	pub := ""
	if err == nil && len(conflicts) == 0 {
		// The turns merged so far are in main now: main's head is the
		// session branch's (published, or nothing to publish).
		if s, ok := m.Get(w.ID, sid); ok {
			pub, _ = m.cli(w).Head(ctx, s.Project, s.Branch)
		}
	}
	m.update(w.ID, sid, func(s *Session) {
		if pub != "" {
			last := -1
			for i := range s.Turns {
				if s.Turns[i].End != "" && s.Turns[i].Pub == "" {
					s.Turns[i].Pub, s.Turns[i].Pre = pub, s.Turns[i].End
					last = i
				}
			}
			if last >= 0 && pre != "" {
				// The last one's Pre holds what its conflict cards settled.
				s.Turns[last].Pre = pre
			}
		}
		s.Holder, s.Err = "", ""
		switch {
		case err != nil:
			s.State, s.Err = StateError, err.Error()
		case len(conflicts) > 0:
			s.State, s.Conflicts = StateConflict, conflicts
		default:
			s.State, s.Merged, s.Conflicts, s.Queued = StateMerged, len(files), nil, 0
			s.Files = files[:min(len(files), maxFiles)]
		}
	})
	out, _ := m.Get(w.ID, sid)
	if err != nil {
		m.log("warn", fmt.Sprintf("merging session %s back into %s: %v", sid, w.Dir, err))
	}
	return out, err
}

// mayWrite is the merge back's write permission (Gate), always given for a
// personal folder.
func (m *Manager) mayWrite(ctx context.Context, w Workspace) (bool, string) {
	if !w.Org || m.Gate == nil {
		return true, ""
	}
	return m.Gate(ctx, w)
}

func (m *Manager) commitOnly(ctx context.Context, w Workspace, s Session) error {
	c := m.cli(w)
	if err := m.ensureHome(ctx, w); err != nil {
		return err
	}
	// Waiting does not mount anything: an org layer is mounted only once
	// the owner's hook lets the workspace run.
	err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "一轮结束")
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		return nil
	}
	return err
}

// maxFiles bounds the paths a session record keeps of its last merge.
const maxFiles = 200

func (m *Manager) mergeLocked(ctx context.Context, w Workspace, s Session) ([]string, []Conflict, string, error) {
	if err := m.ensureHome(ctx, w); err != nil {
		return nil, nil, "", err
	}
	c := m.cli(w)
	if err := m.ensureMounted(ctx, c, &s); err != nil {
		return nil, nil, "", err
	}
	if err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "一轮结束"); err != nil && !errors.Is(err, ErrConflict) {
		return nil, nil, "", err
	}
	// The head before main comes in: the last turn's Pre.
	pre, err := c.Head(ctx, s.Project, s.Branch)
	if err != nil {
		return nil, nil, "", err
	}
	staleAt := ""
	for try := 0; try < 5; try++ {
		head, man, err := m.recordMain(ctx, w)
		if err != nil {
			return nil, nil, "", err
		}
		var res Commit
		err = c.Run(ctx, &res, "branch", "merge", s.Project, s.Branch, "main", "-m", "合回工作区", "--detail")
		if errors.Is(err, ErrConflict) {
			return nil, MergeConflicts(err), "", nil
		}
		if err != nil {
			return nil, nil, "", err
		}
		if !res.Unchanged {
			// The mount shows the merged head after a commit; the files
			// written into the folder are read from it.
			if err := c.Run(ctx, nil, "workspace", "commit", s.Handle); err != nil && !errors.Is(err, ErrConflict) {
				return nil, nil, "", err
			}
		}
		changes, err := c.Diff(ctx, s.Project, s.Branch, head)
		if err != nil {
			return nil, nil, "", err
		}
		// LayerFS reports a path whose kind changed as modified, with its
		// new type: a file that became a folder (dir), a folder that
		// became a file (file, where main recorded a folder).
		var files []Change
		var goneDirs []string  // folders the session removed or made a file
		var goneFiles []string // files the session made a folder
		for _, ch := range changes {
			rel := strings.TrimPrefix(ch.Path, "/")
			switch {
			case ch.Type == "dir" && ch.Change == "removed":
				goneDirs = append(goneDirs, rel)
			case ch.Type == "dir" && ch.Change == "modified":
				goneFiles = append(goneFiles, rel)
			case ch.Type == "dir":
			default:
				files = append(files, ch)
				if _, had := man[rel]; !had && ch.Change == "modified" && underDir(man, rel) {
					goneDirs = append(goneDirs, rel)
				}
			}
		}
		if len(files) == 0 && len(goneFiles) == 0 {
			return nil, nil, pre, nil
		}
		// Check every file first: the folder must still hold what main
		// recorded, else someone changed it meanwhile.
		stale := false
		check := func(rel string, ok bool) {
			if !ok && !stale {
				stale, staleAt = true, rel
			}
		}
		for _, rel := range goneFiles {
			e, had := man[rel]
			check(rel, had && Unchanged(w.Dir, rel, &e))
		}
		for _, ch := range files {
			rel := strings.TrimPrefix(ch.Path, "/")
			var e *Entry
			if x, ok := man[rel]; ok {
				e = &x
			}
			check(rel, Unchanged(w.Dir, rel, e) || e == nil && replaced(w.Dir, rel, goneDirs, goneFiles))
		}
		if stale {
			continue
		}
		// What goes away first (files, the files that became folders, then
		// the removed folders deepest first), so a path whose kind changed
		// makes way before the new one is placed.
		placed := map[string]Entry{} // what was written, as written
		put := func(ch Change) error {
			rel := strings.TrimPrefix(ch.Path, "/")
			e, err := m.place(w.Dir, s.Mount, rel)
			if e != nil {
				placed[rel] = *e
			}
			return err
		}
		for _, ch := range files {
			if ch.Change == "removed" {
				if err := put(ch); err != nil {
					return nil, nil, "", err
				}
			}
		}
		for _, rel := range goneFiles {
			if err := insideDir(w.Dir, rel); err != nil {
				return nil, nil, "", err
			}
			if err := os.Remove(filepath.Join(w.Dir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
				return nil, nil, "", err
			}
			files = append(files, Change{Path: "/" + rel, Change: "removed", Type: "file"})
		}
		sort.Slice(goneDirs, func(i, j int) bool { return len(goneDirs[i]) > len(goneDirs[j]) })
		for _, d := range goneDirs {
			if err := insideDir(w.Dir, d); err != nil {
				return nil, nil, "", err
			}
			if err := os.Remove(filepath.Join(w.Dir, filepath.FromSlash(d))); err != nil && !os.IsNotExist(err) {
				return nil, nil, "", fmt.Errorf("会话删掉了目录 %s，但工作区里它还有别的文件：%w", d, err)
			}
		}
		for _, ch := range files {
			if ch.Change != "removed" {
				if err := put(ch); err != nil {
					return nil, nil, "", err
				}
			}
		}
		removeEmptyDirs(w.Dir, files)
		if err := c.Run(ctx, nil, "branch", "publish", s.Project, s.Branch, "--expected", head); err != nil {
			return nil, nil, "", err
		}
		// main now holds the written files: record them as written, so a
		// save from elsewhere since then shows up in the next record.
		if err := m.refreshManifest(w, man, files, placed); err != nil {
			return nil, nil, "", err
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = strings.TrimPrefix(f.Path, "/")
		}
		return paths, nil, pre, nil
	}
	return nil, nil, "", fmt.Errorf("工作区文件夹一直在变，合回重试了 5 次仍没完成（最后变的是 %s）；下一轮结束时再合", staleAt)
}

// replaced reports whether what stands at rel in the folder, where main
// recorded nothing, is in the way only because the session removes it: a
// folder the session removed or made a file (its files are checked on
// their own), or a file the session made a folder where rel's parent goes.
func replaced(dir, rel string, goneDirs, goneFiles []string) bool {
	info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	if err == nil {
		return info.IsDir() && slices.Contains(goneDirs, rel)
	}
	for p := path.Dir(rel); p != "." && p != "/"; p = path.Dir(p) {
		if slices.Contains(goneFiles, p) {
			return true
		}
	}
	return false
}

// place makes the folder's rel what the mount holds: copied through a
// temporary file and a rename, or removed when the mount has none. It
// answers the entry of the file it wrote (nil when it wrote none).
func (m *Manager) place(dir, mount, rel string) (*Entry, error) {
	src := filepath.Join(mount, filepath.FromSlash(rel))
	dst := filepath.Join(dir, filepath.FromSlash(rel))
	guard := func() error { return insideDir(dir, rel) }
	if err := guard(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(src)
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		// Gone from the mount, or its folder became a file there.
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	e, err := copyFile(src, dst, info.Mode().Perm(), guard)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// ErrOutside refuses a folder write whose path leaves the folder through a
// symbolic link.
var ErrOutside = errors.New("路径经符号链接指到工作区文件夹外面，不写")

// insideDir checks that no folder on rel's way down from root is a
// symbolic link (or not a folder): a write there would land outside root.
// Missing folders are fine (they are made as real folders).
func insideDir(root, rel string) error {
	p := root
	parts := strings.Split(path.Dir(rel), "/")
	for _, part := range parts {
		if part == "." || part == "" {
			continue
		}
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w：%s", ErrOutside, rel)
		}
	}
	return nil
}

// copyFile writes src to dst through a temporary file and a rename, and
// answers the entry of what it wrote: taken from the temporary file before
// the rename, so a later save to dst does not count as written.
// guard, when set, is checked again once the temporary file is there and
// right before the rename (the folder may change meanwhile).
func copyFile(src, dst string, perm os.FileMode, guard func() error) (Entry, error) {
	if guard == nil {
		guard = func() error { return nil }
	}
	in, err := os.Open(src)
	if err != nil {
		return Entry{}, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return Entry{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), tmpPrefix+"*")
	if err != nil {
		return Entry{}, err
	}
	fail := func(err error) (Entry, error) {
		tmp.Close()
		os.Remove(tmp.Name())
		return Entry{}, err
	}
	if err := guard(); err != nil {
		return fail(err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), in); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	info, err := os.Lstat(tmp.Name())
	if err != nil {
		return fail(err)
	}
	e := entryOf(info)
	e.SHA256 = hex.EncodeToString(h.Sum(nil))
	if err := guard(); err != nil {
		os.Remove(tmp.Name())
		return Entry{}, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		return Entry{}, err
	}
	return e, nil
}

func removeEmptyDirs(dir string, files []Change) {
	for _, ch := range files {
		if ch.Change != "removed" {
			continue
		}
		for p := filepath.Dir(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(ch.Path, "/")))); strings.HasPrefix(p, dir+string(filepath.Separator)); p = filepath.Dir(p) {
			// Only an empty folder: a file may stand there now.
			if info, err := os.Lstat(p); err != nil || !info.IsDir() || os.Remove(p) != nil {
				break
			}
		}
	}
}

// refreshManifest records the merge's files as main now holds them: the
// entries of what was written, and none for what was removed.
func (m *Manager) refreshManifest(w Workspace, man Manifest, files []Change, placed map[string]Entry) error {
	next := Manifest{}
	for k, v := range man {
		next[k] = v
	}
	for _, ch := range files {
		rel := strings.TrimPrefix(ch.Path, "/")
		if e, ok := placed[rel]; ok {
			next[rel] = e
		} else {
			delete(next, rel)
		}
	}
	return saveManifest(m.manifestPath(w), next)
}

// Waiting lists the sessions of w whose merge waits for write permission,
// in the order their turns ended.
func (m *Manager) Waiting(wsID string) []Session {
	var out []Session
	for _, s := range m.List(wsID) {
		if s.State == StateWaiting {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Queued < out[j].Queued })
	return out
}

// Flush merges back, one by one in the order their turns ended, every
// session of w whose merge waited for write permission (the org plugin
// calls it once this device holds the lease and pulled).
func (m *Manager) Flush(ctx context.Context, w Workspace) (merged int, err error) {
	for _, s := range m.Waiting(w.ID) {
		out, e := m.MergeBack(ctx, w, s.ID)
		if e != nil {
			err = errors.Join(err, e)
			continue
		}
		if out.State == StateWaiting {
			break // lost the permission again
		}
		merged++
	}
	return merged, err
}

// ---------- conflicts ----------

// The choices of a conflict card.
const (
	KeepWorkspace = "workspace" // 留工作区的
	UseSession    = "session"   // 用会话的
	KeepBoth      = "both"      // 两份都留
)

// Resolve settles one conflicting path with the user's choice: the chosen
// content goes into both the folder and the layer, so the next merge finds
// no conflict there. Once no conflict is left, the merge back runs again.
func (m *Manager) Resolve(ctx context.Context, w Workspace, sid, path, choice string) (Session, error) {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return Session{}, fmt.Errorf("会话 %s 没有会话层", sid)
	}
	rel := strings.TrimPrefix(path, "/")
	folder := filepath.Join(w.Dir, filepath.FromSlash(rel))
	layer := filepath.Join(s.Mount, filepath.FromSlash(rel))
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return Session{}, err
	}
	err := func() error {
		if s, ok = m.Get(w.ID, sid); !ok {
			return fmt.Errorf("会话 %s 没有会话层", sid)
		}
		if choice == UseSession {
			// The only choice that writes the folder: like the merge back,
			// only with write permission.
			if ok, holder := m.mayWrite(ctx, w); !ok {
				return fmt.Errorf("%s 持有写入权，现在不能用会话的版本覆盖工作区；拿回写入权后再选", holder)
			}
		}
		if err := m.ensureHome(ctx, w); err != nil {
			return err
		}
		c := m.cli(w)
		if err := m.ensureMounted(ctx, c, &s); err != nil {
			return err
		}
		settled := Settled{Path: rel, Choice: choice}
		switch choice {
		case KeepWorkspace:
			if err := mirror(folder, layer); err != nil {
				return err
			}
		case UseSession:
			if err := insideDir(w.Dir, rel); err != nil {
				return err
			}
			// What the folder holds goes aside first: an undo of the turn
			// puts it back.
			if _, err := os.Lstat(folder); err == nil {
				dir := m.keptDir(w, sid)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return err
				}
				settled.Before = filepath.Join(dir, fmt.Sprintf("%x", time.Now().UnixNano()))
				if err := mirror(folder, settled.Before); err != nil {
					return err
				}
			}
			if err := mirror(layer, folder); err != nil {
				return err
			}
			// What went into the folder: an undo of the turn takes it back
			// while the folder still holds it.
			settled.SHA256, _ = hashFile(folder)
		case KeepBoth:
			// The session's version goes beside the file in the layer only;
			// the merge back writes it into the folder (with permission).
			if _, err := os.Stat(layer); err == nil {
				side := SessionCopyName(rel, time.Now())
				if err := mirror(layer, filepath.Join(s.Mount, filepath.FromSlash(side))); err != nil {
					return err
				}
				settled.Side = side
			}
			if err := mirror(folder, layer); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown choice %q", choice)
		}
		err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "冲突："+choice+" "+rel)
		if err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
		m.update(w.ID, sid, func(r *Session) {
			for i := len(r.Turns) - 1; i >= 0; i-- {
				if r.Turns[i].End != "" {
					r.Turns[i].Settled = append(append([]Settled(nil), r.Turns[i].Settled...), settled)
					return
				}
			}
		})
		return nil
	}()
	l.unlock()
	if err != nil {
		return Session{}, err
	}
	left := 0
	m.update(w.ID, sid, func(s *Session) {
		s.Conflicts = removeConflict(s.Conflicts, "/"+rel)
		left = len(s.Conflicts)
	})
	if left > 0 {
		out, _ := m.Get(w.ID, sid)
		return out, nil
	}
	return m.MergeBack(ctx, w, sid)
}

func removeConflict(list []Conflict, path string) []Conflict {
	out := list[:0]
	for _, c := range list {
		if c.Path != path {
			out = append(out, c)
		}
	}
	return out
}

// mirror makes dst what src is: a copy, or removed when src is missing.
func mirror(src, dst string) error {
	info, err := os.Stat(src)
	if os.IsNotExist(err) {
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, err = copyFile(src, dst, info.Mode().Perm(), nil)
	return err
}

// SessionCopyName is where 「两份都留」 puts the session's version:
// 名字.会话修改-时间.扩展名, beside the file, as Cloister's sync keeps a
// local change (名字.本机修改-时间.扩展名).
func SessionCopyName(rel string, at time.Time) string {
	dir, base := filepath.Split(filepath.FromSlash(rel))
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	return filepath.ToSlash(filepath.Join(dir, name+".会话修改-"+at.Format("20060102-150405")+ext))
}

// ---------- end and removal ----------

// Unmerged reports whether the session's layer holds changes main does not.
func (m *Manager) Unmerged(ctx context.Context, w Workspace, sid string) (bool, error) {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return false, nil
	}
	if s.Deliver {
		// Its owner plugin delivers what it holds; nothing goes back here.
		return false, nil
	}
	if s.State == StateWaiting || s.State == StateConflict || s.State == StateError {
		return true, nil
	}
	// Under the merge lock: a running turn's checkpoint commits the same
	// mount, and LayerFS answers Busy to a second commit meanwhile.
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return false, err
	}
	defer l.unlock()
	c := m.cli(w)
	// What the session wrote and did not commit yet (a turn under way)
	// counts: it is committed first, so the probe below sees it.
	if err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "检查没合回的改动"); err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
		return false, err
	} else if errors.Is(err, ErrConflict) {
		return true, nil
	}
	changes, err := m.gain(ctx, c, s)
	if errors.Is(err, ErrConflict) {
		return true, nil
	}
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, ch := range changes {
		if ch.Type != "dir" {
			return true, nil
		}
	}
	return false, nil
}

// gain is what main would gain from the session's committed changes,
// deletions included: main merged with the session's branch into a probe
// Branch, compared with main. A conflict answers ErrConflict.
func (m *Manager) gain(ctx context.Context, c *CLI, s Session) ([]Change, error) {
	probe := fmt.Sprintf("probe-%d", time.Now().UnixNano())
	if err := c.Run(ctx, nil, "branch", "merge", s.Project, s.Branch, "main", "--into", probe); err != nil {
		return nil, err
	}
	defer c.Run(context.WithoutCancel(ctx), nil, "branch", "remove", s.Project, probe)
	return c.Diff(ctx, s.Project, probe, "main")
}

// Changed lists the files a session's layer holds that differ from main
// (committed or not), conflicting ones first.
func (m *Manager) Changed(ctx context.Context, w Workspace, sid string) ([]string, error) {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return nil, fmt.Errorf("会话 %s 没有会话层", sid)
	}
	c := m.cli(w)
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimPrefix(p, "/")
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, x := range s.Conflicts {
		add(x.Path)
	}
	if st, err := c.WorkspaceStatus(ctx, s.Handle); err == nil {
		for _, ch := range st.Changes {
			if ch.Type != "dir" {
				add(ch.Path)
			}
		}
	}
	if changes, err := m.gain(ctx, c, s); err == nil {
		// Committed deletions count (a turn whose merge waits).
		for _, ch := range changes {
			if ch.Type != "dir" {
				add(ch.Path)
			}
		}
		return out, nil
	}
	// A conflict: the branch against main, without what reads as removed
	// there (files main gained since the session last brought it in).
	changes, err := c.Diff(ctx, s.Project, s.Branch, "main")
	if err != nil {
		return out, nil
	}
	for _, ch := range changes {
		if ch.Type != "dir" && ch.Change != "removed" {
			add(ch.Path)
		}
	}
	return out, nil
}

// ErrUnmerged refuses removing a layer whose changes are not merged back.
var ErrUnmerged = errors.New("这个会话有没合回的改动")

// Remove ends the session's layer: unmounted, its branch removed and its
// folder deleted. Without discard, a layer with unmerged changes is kept
// and ErrUnmerged returned.
func (m *Manager) Remove(ctx context.Context, w Workspace, sid string, discard bool) error {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return nil
	}
	if !discard {
		un, err := m.Unmerged(ctx, w, sid)
		if err != nil {
			return err
		}
		if un {
			return ErrUnmerged
		}
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	if s, ok = m.Get(w.ID, sid); !ok {
		return nil
	}
	c := m.cli(w)
	if err := c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--discard", "--force"); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if mountedAt(s.Mount) {
		_ = exec.CommandContext(ctx, "umount", "-f", s.Mount).Run()
	}
	for _, b := range append(append([]string(nil), s.Old...), s.Branch) {
		if err := c.Run(ctx, nil, "branch", "remove", s.Project, b); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	m.removeExports(w, sid, "")
	os.RemoveAll(m.keptDir(w, sid))
	if err := os.Remove(s.Mount); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除会话层目录 %s：%w", s.Mount, err)
	}
	m.mu.Lock()
	delete(m.recs, key(w.ID, sid))
	err := m.saveLocked()
	m.mu.Unlock()
	return err
}

// Compact reclaims the space of removed branches (store compact). LayerFS
// refuses while any Workspace of the Store is mounted, so every session
// layer of w is committed and unmounted first; each is mounted again when
// its session next runs. The caller stops the sessions' runtimes first.
func (m *Manager) Compact(ctx context.Context, w Workspace) error {
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	if err := m.ensureHome(ctx, w); err != nil {
		return err
	}
	c := m.cli(w)
	for _, s := range m.List(w.ID) {
		if _, err := c.WorkspaceStatus(ctx, s.Handle); err == nil {
			if err := c.Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "清理前"); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
			if err := c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--force"); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		} else if mountedAt(s.Mount) {
			// A mount of a daemon that died: only the kernel holds it.
			_ = exec.CommandContext(ctx, "umount", "-f", s.Mount).Run()
		}
		// Holders a dead daemon left block compaction too.
		m.repairHolders(ctx, c, s)
	}
	// The daemon keeps the Store open until it ends, about a minute after
	// its last unmount: until then compact answers Conflict ("Store
	// sidecar remains after seal") or InUse.
	deadline := time.Now().Add(compactWait)
	for {
		err := c.Run(ctx, nil, "store", "compact", storeOf(projectOf(w)))
		if err == nil || !(errors.Is(err, ErrConflict) || errors.Is(err, ErrInUse)) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// compactWait bounds how long Compact waits for the daemon to let go of
// the Store.
var compactWait = 2 * time.Minute

// Checkpoint commits a running turn's changes so far (ADR 0015 决定 4): a
// daemon that dies loses only what was written since. The Branch has not
// moved mid-turn, so the commit writes no conflict markers.
func (m *Manager) Checkpoint(ctx context.Context, w Workspace, sid string) error {
	s, ok := m.Get(w.ID, sid)
	if !ok {
		return nil
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	if s, ok = m.Get(w.ID, sid); !ok {
		return nil
	}
	err := m.cli(w).Run(ctx, nil, "workspace", "commit", s.Handle, "-m", "检查点")
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		return nil
	}
	return err
}

// Recover reconciles the layers of w after a crash (phase 0 「崩溃与恢复」):
// a mount whose daemon died is forced off (LayerFS cannot), a mount taken
// off behind LayerFS's back is unmounted in LayerFS, and the mount holders
// a dead daemon left (they block compact and branch remove) are settled
// and released. Committed turns survive a daemon crash; what it had not
// committed is lost. Each layer is mounted again when its session runs.
func (m *Manager) Recover(ctx context.Context, w Workspace) {
	if m.Unavailable(w) != "" {
		return
	}
	l := m.wsLock(w.ID)
	if err := l.lock(ctx); err != nil {
		return
	}
	defer l.unlock()
	if err := m.ensureHome(ctx, w); err != nil {
		m.log("warn", fmt.Sprintf("recovering the session layers of %s: %v", w.ID, err))
		return
	}
	c := m.cli(w)
	for _, s := range m.List(w.ID) {
		_, err := c.WorkspaceStatus(ctx, s.Handle)
		switch {
		case err == nil && !mountedAt(s.Mount):
			// Unmounted outside LayerFS: the daemon still thinks it is.
			_ = c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--discard", "--force")
		case err != nil && mountedAt(s.Mount):
			// The daemon is gone; the kernel's NFS mount is left.
			_ = exec.CommandContext(ctx, "umount", "-f", s.Mount).Run()
		}
		m.repairHolders(ctx, c, s)
	}
}

// repairHolders settles and releases the mount holders of a session's
// Branch whose owning daemon is proven gone (ownerGone: same evidence as
// LayerFS's own admission, never a guess from the pid alone).
func (m *Manager) repairHolders(ctx context.Context, c *CLI, s Session) {
	var list struct {
		Items []struct {
			Operation string `json:"operation"`
			Status    string `json:"status"`
			Liveness  string `json:"liveness"`
			Owner     string `json:"owner_runtime"`
			Boot      string `json:"owner_boot"`
		} `json:"items"`
	}
	if err := c.Run(ctx, &list, "store", "repair-mount-holders", s.Project, s.Branch, "list", "--detail"); err != nil {
		return
	}
	for _, it := range list.Items {
		if it.Operation == "" || !ownerGone(it.Owner, it.Boot) {
			continue
		}
		if it.Status != "uncertain" || it.Liveness == "live" {
			if err := c.Run(ctx, nil, "store", "repair-mount-holders", s.Project, s.Branch, "settle", "--op", it.Operation); err != nil {
				// "still looks live": its daemon is gone (checked above).
				_ = c.Run(ctx, nil, "store", "repair-mount-holders", s.Project, s.Branch, "settle", "--op", it.Operation, "--force")
			}
		}
		if err := c.Run(ctx, nil, "store", "repair-mount-holders", s.Project, s.Branch, "release", "--op", it.Operation); err != nil {
			m.log("warn", fmt.Sprintf("releasing mount holder %s of %s: %v", it.Operation, s.Branch, err))
		} else {
			m.log("info", fmt.Sprintf("released mount holder %s of %s (its daemon is gone)", it.Operation, s.Branch))
		}
	}
}

// Initialized reports whether workspace w has already been imported into
// LayerFS (its first layer was opened).
func (m *Manager) Initialized(w Workspace) bool {
	if len(m.List(w.ID)) > 0 {
		return true
	}
	_, err := os.Stat(m.manifestPath(w))
	return err == nil
}

// Size is the bytes the workspace's LayerFS root takes on disk (for
// personal folders, the shared root).
func (m *Manager) Size(w Workspace) int64 {
	var n int64
	filepath.WalkDir(m.root(w), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// Purge removes an org workspace's layers whole (ADR 0015 决定 8): every
// mount forced off, then its LayerFS root and its mount folder deleted.
// Stopping the sessions is the caller's, before this. Unmerged changes go
// with it. It takes the workspace's merge lock, so a merge under way ends
// first; one waiting for the lock finds no record after it and does
// nothing.
func (m *Manager) Purge(ctx context.Context, wsID string) error {
	l := m.wsLock(wsID)
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	w := Workspace{ID: wsID, Org: true}
	c := m.cli(w)
	var errs []error
	for _, s := range m.List(wsID) {
		_ = c.Run(ctx, nil, "workspace", "unmount", s.Handle, "--discard", "--force")
		if mountedAt(s.Mount) {
			if err := exec.CommandContext(ctx, "umount", "-f", s.Mount).Run(); err != nil {
				errs = append(errs, fmt.Errorf("umount %s: %w", s.Mount, err))
			}
		}
	}
	// Mounts no record names (a record lost in a crash) go too.
	if ents, err := os.ReadDir(m.OrgMounts(wsID)); err == nil {
		for _, e := range ents {
			p := filepath.Join(m.OrgMounts(wsID), e.Name())
			if mountedAt(p) {
				if err := exec.CommandContext(ctx, "umount", "-f", p).Run(); err != nil {
					errs = append(errs, fmt.Errorf("umount %s: %w", p, err))
				}
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for _, d := range []string{m.OrgRoot(wsID), m.OrgMounts(wsID)} {
		if err := os.RemoveAll(d); err != nil {
			errs = append(errs, err)
		}
	}
	m.mu.Lock()
	m.loadLocked()
	for k, s := range m.recs {
		if s.Workspace == wsID {
			delete(m.recs, k)
		}
	}
	delete(m.homes, m.OrgRoot(wsID)+"\x00"+storeOf(projectOf(w)))
	if err := m.saveLocked(); err != nil {
		errs = append(errs, err)
	}
	m.mu.Unlock()
	return errors.Join(errs...)
}

// Leftover reports whether an org workspace still has layers on disk.
func (m *Manager) Leftover(wsID string) bool {
	for _, d := range []string{m.OrgRoot(wsID), m.OrgMounts(wsID)} {
		if _, err := os.Stat(d); err == nil {
			return true
		}
	}
	return false
}
