package termsess

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// ManagedHooks keeps Alcove's status hooks in the configuration of the
// programs that take them (statusPrograms), on by default: they go in the
// first time Alcove opens such a program, and again whenever they went
// missing, until the user turns them off (all of them, or one program's).
// Turning them off takes them out, and they are not put back.
//
// What it decided is kept in one file beside the hook script; what it
// could not do (a file holding what Alcove cannot merge safely) is kept
// there too, for the settings and the terminal's header to say.
type ManagedHooks struct {
	path string
	mu   sync.Mutex
}

// managedState is the file of ManagedHooks.
type managedState struct {
	// Off turns every program's hooks off.
	Off      bool                     `json:"off,omitempty"`
	Programs map[string]*managedEntry `json:"programs,omitempty"`
}

type managedEntry struct {
	// Off turns this program's hooks off.
	Off bool `json:"off,omitempty"`
	// Installed is set once Alcove has put them in (or found them there):
	// the first install is announced, later repairs are not.
	Installed bool `json:"installed,omitempty"`
	// Problem is why the last try left the file alone, in File.
	Problem string `json:"problem,omitempty"`
	File    string `json:"file,omitempty"`
}

// NewManagedHooks keeps its state in dir.
func NewManagedHooks(dir string) *ManagedHooks {
	return &ManagedHooks{path: filepath.Join(dir, "status-hooks.json")}
}

// Supported reports whether Alcove can put status hooks in program's
// configuration.
func Supported(program string) bool {
	_, ok := statusPrograms[program]
	return ok
}

// StatusPrograms are the programs that take status hooks, in order.
func StatusPrograms() []string {
	out := make([]string, 0, len(statusPrograms))
	for p := range statusPrograms {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (m *ManagedHooks) load() managedState {
	var st managedState
	if err := fsutil.ReadJSON(m.path, &st); err != nil {
		st = managedState{} // missing or unreadable: everything on
	}
	if st.Programs == nil {
		st.Programs = map[string]*managedEntry{}
	}
	return st
}

func (m *ManagedHooks) save(st managedState) error {
	return fsutil.WriteJSON(m.path, st, 0o600)
}

func (st managedState) entry(program string) *managedEntry {
	e := st.Programs[program]
	if e == nil {
		e = &managedEntry{}
		st.Programs[program] = e
	}
	return e
}

// HookPolicy is what the user chose and what Alcove found for a program.
type HookPolicy struct {
	// AllOn is the switch for every program, ProgramOn this program's.
	AllOn, ProgramOn bool
	// Installed is set once Alcove has put the hooks in.
	Installed bool
	// Problem is why the last try left File alone ("" when it went in).
	Problem, File string
}

// On reports whether the hooks are to be there.
func (p HookPolicy) On() bool { return p.AllOn && p.ProgramOn }

// Policy is program's switches and how the last try went.
func (m *ManagedHooks) Policy(program string) HookPolicy {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load()
	p := HookPolicy{AllOn: !st.Off, ProgramOn: true}
	if e := st.Programs[program]; e != nil {
		p.ProgramOn, p.Installed, p.Problem, p.File = !e.Off, e.Installed, e.Problem, e.File
	}
	return p
}

// Ensured is what Ensure did for a program.
type Ensured struct {
	Program string
	// Path is the program's configuration file.
	Path string
	// Wrote are the files changed (a backup of each beside it).
	Wrote []string
	// First is the first time Alcove put them in: the one time it says so.
	First bool
	// Problem is why a file was left alone, in File.
	Problem, File string
}

// Ensure puts program's hooks in when they are on and not all there (a
// file deleted, a handler removed, Alcove's Node moved). It does nothing for
// a program without status hooks, one turned off, or without Node.
func (m *ManagedHooks) Ensure(program, node, script string) Ensured {
	r := Ensured{Program: program, Path: StatusPath(program)}
	if !Supported(program) || node == "" || script == "" || r.Path == "" {
		return r
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load()
	if st.Off || st.Programs[program] != nil && st.Programs[program].Off {
		return r
	}
	wrote, err := changeStatusHooks(program, node, script, true)
	r.Wrote = wrote
	e := st.entry(program)
	before := *e
	if err != nil {
		r.Problem, r.File = problemOf(err, r.Path)
		e.Problem, e.File = r.Problem, r.File
	} else {
		e.Problem, e.File = "", ""
		r.First = !e.Installed && len(wrote) > 0
		e.Installed = true
	}
	if *e != before {
		_ = m.save(st)
	}
	return r
}

// EnsureFound is Ensure for every program Alcove already put its hooks in,
// whose configuration folder is still there: it mends them at start. A
// program that was never opened from Alcove is left alone until it is.
func (m *ManagedHooks) EnsureFound(node, script string) []Ensured {
	var out []Ensured
	for _, program := range StatusPrograms() {
		if dir := statusDir(program); dir == "" {
			continue
		} else if _, err := os.Stat(dir); err != nil {
			continue
		}
		if !m.Policy(program).Installed {
			continue
		}
		if r := m.Ensure(program, node, script); len(r.Wrote) > 0 || r.Problem != "" {
			out = append(out, r)
		}
	}
	return out
}

// SetAll turns every program's hooks on or off. Off takes them out of
// every program's configuration; on puts them back where programs ran.
func (m *ManagedHooks) SetAll(on bool, node, script string) error {
	m.mu.Lock()
	st := m.load()
	st.Off = !on
	err := m.save(st)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if on {
		m.EnsureFound(node, script)
		return nil
	}
	var errs []error
	for _, program := range StatusPrograms() {
		errs = append(errs, m.remove(program, script))
	}
	return errors.Join(errs...)
}

// SetProgram turns program's hooks on (putting them in now) or off
// (taking them out).
func (m *ManagedHooks) SetProgram(program string, on bool, node, script string) error {
	if !Supported(program) {
		return errors.New("此环境无法配置状态钩子")
	}
	m.mu.Lock()
	st := m.load()
	st.entry(program).Off = !on
	err := m.save(st)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if !on {
		return m.remove(program, script)
	}
	if r := m.Ensure(program, node, script); r.Problem != "" {
		return &HookFileError{Path: r.File, Err: errors.New(r.Problem)}
	}
	return nil
}

// remove takes program's hooks out. A file that never held Alcove's (one of
// someone else's under Alcove's name) has nothing to take out.
func (m *ManagedHooks) remove(program, script string) error {
	if script == "" {
		return errors.New("此环境无法配置状态钩子")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Taking out needs no Node: only the script names Alcove's commands.
	_, err := changeStatusHooks(program, "node", script, false)
	if errors.Is(err, errNotOurs) {
		err = nil
	}
	st := m.load()
	e := st.entry(program)
	if err != nil {
		e.Problem, e.File = problemOf(err, StatusPath(program))
	} else {
		e.Problem, e.File = "", ""
	}
	_ = m.save(st)
	return err
}

func problemOf(err error, path string) (why, file string) {
	var fe *HookFileError
	if errors.As(err, &fe) {
		return fe.Err.Error(), fe.Path
	}
	return err.Error(), path
}

// Coverage is how a terminal session of program learns what the program
// is doing: true when hooks tell it (Claude Code and Codex get theirs at
// launch; the others when Alcove's status hooks are in), else why not.
// The session then reads the program's own reports (OSC 7501) and its
// screen, which can miss a state or be late.
func (m *ManagedHooks) Coverage(program string) (bool, string) {
	if !Supported(program) {
		return CoverageOf(program, HookPolicy{})
	}
	return CoverageOf(program, m.Policy(program))
}

// CoverageOf is Coverage with program's policy at hand.
func CoverageOf(program string, p HookPolicy) (bool, string) {
	switch {
	case program == Shell || program == "" || Rich(program):
		return true, ""
	case !Supported(program):
		return false, "这个 CLI 不支持 Alcove 的状态钩子"
	}
	switch {
	case !p.AllOn:
		return false, "状态钩子已在设置里全部关闭"
	case !p.ProgramOn:
		return false, "这个 CLI 的状态钩子已在设置里关闭"
	case p.Problem != "":
		return false, p.Problem
	}
	return true, ""
}
