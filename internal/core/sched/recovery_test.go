package sched

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

// state is everything a restart must bring back.
func state(s *Scheduler) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	tasks := map[string]string{}
	for id, t := range s.tasks {
		tasks[id] = fmt.Sprintf("%+v", t)
	}
	active := map[string]bool{}
	for id := range s.active {
		active[id] = true
	}
	return map[string]any{"tasks": tasks, "active": active, "charges": fmt.Sprint(s.charges), "limits": s.limits, "seq": s.seq, "last": fmt.Sprint(s.last)}
}

// op applies one random mutation; many are refused, which is the point.
func op(s *Scheduler, rng *rand.Rand, key string) {
	id := fmt.Sprint(rng.Intn(20))
	t, _ := s.Get(id)
	lease := t.Active().Lease
	switch rng.Intn(14) {
	case 0, 1, 2:
		s.Submit(key, Spec{ID: id, Workspace: fmt.Sprint(rng.Intn(3)), Folder: fmt.Sprint(rng.Intn(6)), Bot: "b", Card: id, CardsPerDay: 12, Timeout: time.Minute, WallTime: 3 * time.Minute})
	case 3, 4, 5:
		s.Claim(key, id, "w")
	case 6:
		s.Heartbeat(key, id, lease, rng.Intn(3))
	case 7:
		s.Finish(key, id, lease, []Failure{Success, Transient, Interrupted, Permanent}[rng.Intn(4)], "r")
	case 8:
		s.Park(key, id, lease, t.Parked.IsZero())
	case 9:
		s.Reap(key, id, lease)
	case 10:
		s.AddDependency(key, id, fmt.Sprint(rng.Intn(20)))
	case 11:
		s.Interrupt(key, id, lease, Interrupted, "restart")
	case 12:
		s.Adopt(key, id, lease)
	default:
		if rng.Intn(5) == 0 {
			s.Cancel(key, id)
		}
	}
}

func invariants(t *testing.T, s *Scheduler) {
	t.Helper()
	workspace, folder := map[string]int{}, map[string]int{}
	for _, v := range s.List("") {
		open := 0
		for i, r := range v.Runs {
			if r.Number != i+1 || r.Lease == "" {
				t.Fatal("run numbering", v)
			}
			if r.Ended.IsZero() {
				open++
			}
		}
		if (open == 1) != (v.State == Running) || open > 1 || !v.Parked.IsZero() && v.State != Running || len(v.Runs) > maxRuns {
			t.Fatal("state and runs disagree", v)
		}
		if v.State == Running {
			folder[v.Folder]++
			if v.Parked.IsZero() {
				workspace[v.Workspace]++
			}
			for _, dep := range v.DependsOn {
				if p, _ := s.Get(dep); p.State != Succeeded {
					t.Fatal("ran before its prerequisite", v, p)
				}
			}
		}
	}
	for f, n := range folder {
		if n > 1 {
			t.Fatal("folder shared", f, n)
		}
	}
}

// Whatever sequence of operations happened, reopening and compacting
// bring back exactly the same state, and the invariants hold throughout.
func TestRandomOperationsSurviveReopenAndCompaction(t *testing.T) {
	for seed := range int64(8) {
		rng := rand.New(rand.NewSource(seed))
		s, now := fixture(t)
		for i := range 400 {
			*now = now.Add(time.Duration(rng.Intn(20)) * time.Second)
			op(s, rng, fmt.Sprint(i))
			if i%25 != 0 {
				continue
			}
			invariants(t, s)
			before := state(s)
			switch rng.Intn(2) {
			case 0:
				must(t, s.Close())
				s = openTest(t, s.path, now)
			case 1:
				s.mu.Lock()
				must(t, s.compact())
				s.mu.Unlock()
			}
			if after := state(s); !reflect.DeepEqual(before, after) {
				t.Fatalf("seed %d step %d:\n%v\n%v", seed, i, before, after)
			}
		}
	}
}

func TestCompaction(t *testing.T) {
	s, now := fixture(t)
	must(t, s.Configure("old limits", Limits{Global: 9}))
	must(t, s.Configure("limits", Limits{Global: 5}))
	finish := func(id string) {
		_, err := s.Finish("end/"+id, id, start(t, s, id).Active().Lease, Success, "ok")
		must(t, err)
	}
	for _, id := range []string{"gone", "dep", "recent"} {
		submit(t, s, Spec{ID: id, Payload: "text of " + id})
	}
	finish("gone")
	finish("dep")
	submit(t, s, Spec{ID: "stuck"})
	stuck := start(t, s, "stuck")
	_, err := s.Finish("stuck", "stuck", stuck.Active().Lease, Budget, "")
	must(t, err)
	submit(t, s, Spec{ID: "waits", DependsOn: []string{"dep"}, Payload: "keep"})
	*now = now.Add(31 * 24 * time.Hour)
	finish("recent")
	waits := start(t, s, "waits")
	for i := range 50 {
		_, err = s.Heartbeat(fmt.Sprint("beat", i), "waits", waits.Active().Lease, i%2)
		must(t, err)
	}
	size := s.offset
	s.mu.Lock()
	must(t, s.compact())
	s.mu.Unlock()
	if s.offset >= size {
		t.Fatal("did not shrink")
	}
	for id, want := range map[string]bool{"gone": false, "dep": true, "recent": true, "stuck": true, "waits": true} {
		if _, ok := s.Get(id); ok != want {
			t.Fatal(id, ok)
		}
	}
	// Usage and state receipts still replay; nothing is charged twice.
	for _, key := range []string{"beat1", "beat49"} {
		_, err = s.Heartbeat(key, "waits", waits.Active().Lease, 1)
		must(t, err)
	}
	if v, _ := s.Get("waits"); v.Tokens != 25 || v.Payload != "keep" {
		t.Fatal(v)
	}
	if _, err = s.Submit("new/dep", Spec{ID: "dep", Payload: "other"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if s.Limits().Global != 5 {
		t.Fatal(s.Limits())
	}
	// Writes go on in the new file, and an unfinished compaction is ignored.
	submit(t, s, Spec{ID: "after"})
	must(t, s.Close())
	must(t, os.WriteFile(s.path+".tmp", []byte("half"), 0600))
	s = openTest(t, s.path, now)
	if _, ok := s.Get("after"); !ok {
		t.Fatal("lost a write after compaction")
	}
	if _, err = os.Stat(s.path + ".tmp"); err == nil {
		t.Fatal("left the unfinished file")
	}
}

func TestCompactsBySize(t *testing.T) {
	s, _ := fixture(t)
	s.compactAt = 4096
	submit(t, s, Spec{ID: "a"})
	a := start(t, s, "a")
	shrunk := false
	for i := range 20 {
		before := s.offset
		v, err := s.Heartbeat(fmt.Sprint(i), "a", a.Active().Lease, 0)
		must(t, err)
		if v.State != Running {
			t.Fatal(v)
		}
		shrunk = shrunk || s.offset < before
	}
	if !shrunk || s.compactAt != compactAt {
		t.Fatal(s.offset, s.compactAt)
	}
	_, err := s.Finish("end", "a", a.Active().Lease, Success, "")
	must(t, err)
}

func TestSalvage(t *testing.T) {
	s, now := fixture(t)
	submit(t, s, Spec{ID: "a"})
	good := s.offset
	submit(t, s, Spec{ID: "b"})
	submit(t, s, Spec{ID: "c"})
	must(t, s.Close())
	data, err := os.ReadFile(s.path)
	must(t, err)
	data[good+30] ^= 1
	must(t, os.WriteFile(s.path, data, 0600))
	if _, err = Open(s.path, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	backup, err := Salvage(s.path)
	must(t, err)
	if kept, err := os.ReadFile(backup); err != nil || string(kept) != string(data) {
		t.Fatal("backup differs", err)
	}
	s = openTest(t, s.path, now)
	if l := s.List(""); len(l) != 1 || l[0].ID != "a" {
		t.Fatal(l)
	}
}

func TestViewFollows(t *testing.T) {
	s, now := fixture(t)
	submit(t, s, Spec{ID: "a"})
	v, err := View(s.path, Options{Now: s.opt.Now})
	must(t, err)
	if len(v.Queue()) != 1 {
		t.Fatal(v.Queue())
	}
	if _, err = v.Cancel("x", "a"); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	a := start(t, s, "a")
	*now = now.Add(time.Second)
	_, err = s.Heartbeat("beat", "a", a.Active().Lease, 0)
	must(t, err)
	_, err = s.Heartbeat("beat2", "a", a.Active().Lease, 0)
	must(t, err)
	s.mu.Lock()
	must(t, s.compact())
	s.mu.Unlock()
	_, err = s.Finish("end", "a", a.Active().Lease, Success, "")
	must(t, err)
	events, err := v.Refresh()
	must(t, err)
	if last := events[len(events)-1]; last.Op != "finish" || last.State != Succeeded || events[0].Seq != 2 {
		t.Fatal(events)
	}
	if events, err = v.Refresh(); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
	must(t, v.Close())
}

func TestParkedTaskFreesCapacity(t *testing.T) {
	s, now := fixture(t)
	must(t, s.Configure("limit", Limits{Global: 1}))
	submit(t, s, Spec{ID: "a", Folder: "f", WallTime: 10 * time.Minute})
	submit(t, s, Spec{ID: "same folder", Folder: "f"})
	submit(t, s, Spec{ID: "b"})
	a := start(t, s, "a")
	lease := a.Active().Lease
	if len(s.Ready()) != 0 {
		t.Fatal(s.Queue())
	}
	*now = now.Add(30 * time.Second)
	_, err := s.Park("park", "a", lease, true)
	must(t, err)
	if r := s.Ready(); len(r) != 1 || r[0].ID != "b" {
		t.Fatal(s.Queue())
	}
	// A night's wait for an answer neither loses the worker nor uses up time.
	*now = now.Add(9 * time.Hour)
	if _, err = s.Reap("reap", "a", lease); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	_, err = s.Park("resume", "a", lease, false)
	must(t, err)
	for i := range 19 {
		*now = now.Add(30 * time.Second)
		_, err = s.Heartbeat(fmt.Sprint("beat", i), "a", lease, 0)
		if (err != nil) != (i == 18) {
			t.Fatal(i, err)
		}
	}
	v, err := s.Reap("wall", "a", lease)
	must(t, err)
	if v.State != Human || v.Runs[0].Failure != Budget {
		t.Fatal(v)
	}
}

func TestInterruptedRunsAreNotFailures(t *testing.T) {
	s, now := fixture(t)
	submit(t, s, Spec{ID: "a"})
	for i := range maxRuns {
		a := start(t, s, "a")
		if i == 1 {
			_, err := s.MarkSent("sent", "a", a.Active().Lease)
			must(t, err)
			if v, _ := s.Get("a"); !v.Runs[i].Sent || v.Runs[0].Sent {
				t.Fatal(v)
			}
		}
		*now = now.Add(time.Hour) // the lease lapsed while the host was down
		if i == 2 {
			_, err := s.Adopt("adopt", "a", a.Active().Lease)
			must(t, err)
			must(t, s.CheckLease("a", a.Active().Lease))
		}
		v, err := s.Interrupt(fmt.Sprint("stop", i), "a", a.Active().Lease, Interrupted, "")
		must(t, err)
		if (v.State == Human) != (i == maxRuns-1) {
			t.Fatal(i, v)
		}
		*now = now.Add(time.Minute)
	}
}

func TestPlaceChecksOnlyWhatMoves(t *testing.T) {
	s, _ := fixture(t)
	for _, id := range []string{"a", "b"} {
		submit(t, s, Spec{ID: id, Device: "d", Executor: "x"})
		start(t, s, id)
	}
	must(t, s.Configure("lower", Limits{Global: 1, Device: 1, Executor: 1}))
	s.SetPressure("内存紧张")
	a, _ := s.Get("a")
	_, err := s.Place("stay", "a", a.Active().Lease, "d", "x")
	must(t, err)
	_, err = s.Place("away", "a", a.Active().Lease, "e", "")
	must(t, err)
	if _, err = s.Place("back", "a", a.Active().Lease, "d", ""); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
}

// Producers, workers, readers and compaction at once; run with -race.
func TestConcurrentWorkersAndCompaction(t *testing.T) {
	s, _ := fixture(t)
	s.compactAt = 8 << 10
	must(t, s.Configure("limit", Limits{Global: 3}))
	var wg sync.WaitGroup
	const n = 60
	for i := range n {
		wg.Go(func() {
			if _, err := s.Submit(fmt.Sprint("new/", i), Spec{ID: fmt.Sprint(i), Folder: fmt.Sprint(i % 5)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	deadline := time.Now().Add(time.Minute)
	for w := range 6 {
		wg.Go(func() {
			for i := 0; time.Now().Before(deadline); i++ {
				running := len(s.RunningTasks(""))
				if running > 3 {
					t.Error("over the limit", running)
				}
				ready := s.Ready()
				if len(ready) == 0 {
					if len(s.Queue()) == 0 && running == 0 {
						return
					}
					time.Sleep(time.Millisecond)
					continue
				}
				run, err := s.Claim(fmt.Sprint(w, "/claim/", i), ready[0].ID, fmt.Sprint(w))
				if errors.Is(err, ErrNotReady) || errors.Is(err, ErrState) {
					continue
				}
				if err == nil {
					_, err = s.Heartbeat(fmt.Sprint(w, "/beat/", i), run.ID, run.Active().Lease, 1)
				}
				if err == nil {
					_, err = s.Finish(fmt.Sprint(w, "/end/", i), run.ID, run.Active().Lease, Success, "")
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for _, v := range s.List("") {
		if v.State != Succeeded || v.Tokens != 1 || len(v.Runs) != 1 {
			t.Fatal(v)
		}
	}
	if len(s.List("")) != n {
		t.Fatal(len(s.List("")))
	}
}
