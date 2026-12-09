package runtime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
)

// Ledger keeps on disk the runtime processes Alcove started and has not seen
// end (ADR 0017 决定 3): after Alcove itself crashed, the next start ends the
// ones still running, with what they started, so no orphan stays behind; the
// tasks resume from their sessions on their next message. Windows needs none:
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
	n := 0
	for _, e := range l.load() {
		started := startTime(e.Pid)
		switch {
		case started == "":
			// The runtime itself is gone. Its group's id cannot be reused
			// while a member lives, so what still runs in it is what the
			// runtime left (tool subprocesses).
			if kill(-e.Pid) == nil {
				n++
			}
		case e.Started != "" && started == e.Started:
			if kill(-e.Pid) == nil {
				n++
			}
		}
		// A pid alive with another start time is another process: left alone.
	}
	l.save(nil)
	return n
}

// startTime is ps's start time of pid, "" when it does not run.
func startTime(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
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
