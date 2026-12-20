package emulator

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// serve-sim --detach leaves a server behind that streams the simulator and
// accepts input until the simulator shuts down. Those Alcove started are
// stopped when nobody holds the device any more. One that was already
// running belongs to the user and is left alone.
type iosHelper struct {
	run    sync.Mutex // one serve-sim start or stop at a time
	typing sync.Mutex // the guest has one pasteboard
	owned  []int      // pids Alcove started, guarded by run
	holds  int        // guarded by iosHelpers
}

var iosHelpers = struct {
	sync.Mutex
	m map[string]*iosHelper
}{m: map[string]*iosHelper{}}

func iosHelperFor(udid string) *iosHelper {
	iosHelpers.Lock()
	defer iosHelpers.Unlock()
	h := iosHelpers.m[udid]
	if h == nil {
		h = &iosHelper{}
		iosHelpers.m[udid] = h
	}
	return h
}

// Hold keeps the device's helper running until the returned function is
// called. The last release stops it in the background. Callers that use a
// device without holding it leave the helper up until Shutdown.
func Hold(d Device) (release func()) {
	if d.Platform != IOS || d.ID == "" {
		return func() {}
	}
	h := iosHelperFor(d.ID)
	iosHelpers.Lock()
	h.holds++
	iosHelpers.Unlock()
	return sync.OnceFunc(func() {
		iosHelpers.Lock()
		h.holds--
		iosHelpers.Unlock()
		go h.stop(d.ID, false)
	})
}

// Shutdown stops every helper Alcove started, before it quits. It waits up
// to timeout for them to exit.
func Shutdown(timeout time.Duration) {
	var all sync.WaitGroup
	iosHelpers.Lock()
	for udid, h := range iosHelpers.m {
		all.Go(func() { h.stop(udid, true) })
	}
	iosHelpers.Unlock()
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

func (h *iosHelper) stop(udid string, force bool) {
	h.run.Lock()
	defer h.run.Unlock()
	iosHelpers.Lock()
	held := h.holds > 0
	iosHelpers.Unlock()
	if len(h.owned) == 0 || held && !force {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// List again before each signal: a pid may belong to someone else by now.
	signal := func(sig os.Signal) (alive bool) {
		running, err := helperProcesses(ctx, udid)
		if err != nil {
			return true
		}
		for _, pid := range running {
			if slices.Contains(h.owned, pid) {
				alive = true
				if p, err := os.FindProcess(pid); err == nil && sig != nil {
					_ = p.Signal(sig)
				}
			}
		}
		return alive
	}
	alive := signal(syscall.SIGTERM)
	for range 20 {
		if !alive {
			break
		}
		time.Sleep(100 * time.Millisecond)
		alive = signal(nil)
	}
	if alive {
		alive = signal(syscall.SIGKILL)
		time.Sleep(50 * time.Millisecond)
		alive = alive && signal(nil)
	}
	if !alive {
		h.owned = nil
	}
}

var helperCommand = regexp.MustCompile(`(^|/)serve-sim-bin(\s|$)|(^|/)serve-sim(\.js)?\s.*--exit-on-simulator-shutdown(\s|$)`)

// helperProcesses lists the detached serve-sim servers of one simulator.
func helperProcesses(ctx context.Context, udid string) ([]int, error) {
	raw, err := run(ctx, 5*time.Second, "", "ps", "-axwwo", "pid=,command=")
	if err != nil {
		return nil, err
	}
	var pids []int
	for line := range strings.SplitSeq(string(raw), "\n") {
		id, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(id)
		if err == nil && pid > 1 && helperCommand.MatchString(cmd) && slices.Contains(strings.Fields(cmd), udid) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// start runs a command that may leave a helper behind and notes whether it
// did, also when the command was cancelled halfway.
func (h *iosHelper) start(ctx context.Context, udid string, fn func() error) error {
	h.run.Lock()
	defer h.run.Unlock()
	before, scanErr := helperProcesses(ctx, udid)
	err := fn()
	if scanErr == nil && len(before) == 0 {
		// Not ctx: the caller may be gone, the helper is not.
		after, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if pids, e := helperProcesses(after, udid); e == nil {
			h.owned = pids
		}
	}
	return err
}
