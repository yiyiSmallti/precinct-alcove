package runtime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ledger keeps on disk the runtime processes Alcove started and has not seen
// end (ADR 0017 决定 3): after Alcove itself crashed, the next start ends the
// ones still running, with what they started, so no orphan stays behind; the
// desktop keeps interrupted sessions in a separate journal. Windows needs none:
// a runtime's job object ends with Alcove.
type Ledger struct {
	Path string
	mu   sync.Mutex
}

// ledgerEntry is one runtime process: its pid, which leads its process
// group, and its command, to tell it from another process given the pid.
type ledgerEntry struct {
	Pid     int    `json:"pid"`
	Command string `json:"command"`
	// Started is ps's start time of the process: with the pid it names this
	// process and no later one given the same pid.
	Started string `json:"started,omitempty"`
}

func (l *Ledger) load() []ledgerEntry {
	var out []ledgerEntry
	if b, err := os.ReadFile(l.Path); err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

func (l *Ledger) save(es []ledgerEntry) {
	os.MkdirAll(filepath.Dir(l.Path), 0o700)
	b, _ := json.Marshal(es)
	tmp := l.Path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, l.Path)
	}
}

func (l *Ledger) add(pid int, command string) {
	if l == nil || l.Path == "" || pid <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.save(append(l.load(), ledgerEntry{Pid: pid, Command: command, Started: startTime(pid)}))
}

func (l *Ledger) remove(pid int) {
	if l == nil || l.Path == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	es := l.load()
	kept := es[:0]
	for _, e := range es {
		if e.Pid != pid {
			kept = append(kept, e)
		}
	}
	l.save(kept)
}

// Reap ends the process groups of the runtimes an earlier Alcove left
// running, those whose pid still runs the recorded command, and empties the
// ledger. Call it at start, before any runtime is launched; it returns how
// many it ended.
func (l *Ledger) Reap() int {
	if l == nil || l.Path == "" || goruntime.GOOS == "windows" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// The ledger is touched every BeatEvery while Alcove runs (Beat), so its
	// time is the crash's to within that: what the runtimes left started
	// between their own start and then.
	var written time.Time
	if st, err := os.Stat(l.Path); err == nil {
		written = st.ModTime()
	}
	n := 0
	for _, e := range l.load() {
		started := startTime(e.Pid)
		switch {
		case started == "":
			// The runtime itself is gone; members of its group may still
			// run (tool subprocesses). Its group id may have been taken by
			// another group since, so only members started after the
			// runtime and before the ledger's last write are its own.
			from, err := time.ParseInLocation(lstartLayout, e.Started, time.Local)
			if err != nil {
				continue
			}
			until := written.Add(BeatEvery)
			for _, m := range groupMembers(e.Pid) {
				if !m.started.Before(from) && !m.started.After(until) && kill(m.pid) == nil {
					n++
				}
			}
		case e.Started != "" && started == e.Started:
			cleanup := collectDetached(e.Pid)
			if startTime(e.Pid) == started && kill(-e.Pid) == nil {
				n++
				cleanup()
			}
		}
		// A pid alive with another start time is another process: left alone.
	}
	l.save(nil)
	return n
}

// BeatEvery is how often Beat touches the ledger.
const BeatEvery = 30 * time.Second

// Beat touches the ledger every BeatEvery until ctx ends, so after a crash
// its time says when Alcove was last alive.
func (l *Ledger) Beat(ctx context.Context) {
	if l == nil || l.Path == "" {
		return
	}
	t := time.NewTicker(BeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			l.mu.Lock()
			if _, err := os.Stat(l.Path); err != nil {
				l.save(nil)
			}
			os.Chtimes(l.Path, now, now)
			l.mu.Unlock()
		}
	}
}

// lstartLayout is ps's lstart format.
const lstartLayout = "Mon Jan _2 15:04:05 2006"

type member struct {
	pid     int
	started time.Time
}

// groupMembers are the live processes of process group pgid.
func groupMembers(pgid int) []member {
	out, err := psCommand(context.Background(), "-A", "-o", "pid=,pgid=,lstart=").Output()
	if err != nil {
		return nil
	}
	var ms []member
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 7 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		g, _ := strconv.Atoi(f[1])
		if g != pgid || pid <= 0 {
			continue
		}
		t, err := time.ParseInLocation(lstartLayout, strings.Join(f[2:7], " "), time.Local)
		if err == nil {
			ms = append(ms, member{pid: pid, started: t})
		}
	}
	return ms
}

// psCommand runs ps in the C locale: in another, such as zh_CN, a start time
// has other words and another number of columns.
func psCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ps", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd
}

// startTime is ps's start time of pid, "" when it does not run.
func startTime(pid int) string {
	out, err := psCommand(context.Background(), "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Started records a runtime process the moment it started, before it
// answered initialize, so a crash meanwhile leaves it reapable too.
func (l *Ledger) Started(pid int, command string) { l.add(pid, command) }

// Ended forgets a runtime process that exited or failed to start.
func (l *Ledger) Ended(pid int) { l.remove(pid) }
