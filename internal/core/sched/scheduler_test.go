package sched

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func openTest(t *testing.T, path string, now *time.Time) *Scheduler {
	t.Helper()
	s, err := Open(path, Options{Now: func() time.Time { return *now }})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}
func fixture(t *testing.T) (*Scheduler, *time.Time) {
	now := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	return openTest(t, filepath.Join(t.TempDir(), "wal"), &now), &now
}
func submit(t *testing.T, s *Scheduler, spec Spec) {
	t.Helper()
	_, err := s.Submit("new/"+spec.ID, spec)
	must(t, err)
}
func start(t *testing.T, s *Scheduler, id string) Task {
	t.Helper()
	v, _ := s.Get(id)
	run, err := s.Claim(fmt.Sprint("claim/", id, "/", len(v.Runs)), id, "worker")
	must(t, err)
	return run
}
func TestLeaseRetryReceipt(t *testing.T) {
	s, now := fixture(t)
	path := s.log.Name()
	if another, err := Open(path, Options{}); err == nil {
		another.Close()
		t.Fatal("two writers")
	}
	submit(t, s, Spec{ID: "a", Payload: "recover me"})
	a := start(t, s, "a")
	must(t, s.Close())
	s = openTest(t, path, now)
	b, err := s.Claim("claim/a/0", "a", "worker")
	must(t, err)
	if a.Active() != b.Active() || b.Payload != "recover me" {
		t.Fatal(b)
	}
	if _, err = s.Cancel("claim/a/0", "a"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		*now = now.Add(time.Minute)
		if _, err = s.Finish("late", "a", a.Active().Lease, Success, ""); !errors.Is(err, ErrLease) {
			t.Fatal(err)
		}
		next, err := s.Reap(fmt.Sprint(i), "a", a.Active().Lease)
		must(t, err)
		if i == 2 {
			if next.State != Human || len(s.Ready()) != 0 {
				t.Fatal(next)
			}
			break
		}
		d := time.Second << i
		if next.RetryAt.Sub(*now) != d || len(s.Ready()) != 0 {
			t.Fatal(next)
		}
		*now = now.Add(d)
		b = start(t, s, "a")
		if _, err = s.Heartbeat("old", "a", a.Active().Lease, 0); !errors.Is(err, ErrLease) {
			t.Fatal(err)
		}
		if _, err = s.Finish("old-result", "a", a.Active().Lease, Success, ""); !errors.Is(err, ErrLease) {
			t.Fatal(err)
		}
		a = b
	}
}

func TestDependenciesAdmission(t *testing.T) {
	s, now := fixture(t)
	submit(t, s, Spec{ID: "a", Folder: "f", Priority: -9})
	submit(t, s, Spec{ID: "b", Folder: "f", Priority: 10})
	submit(t, s, Spec{ID: "c", DependsOn: []string{"a"}})
	submit(t, s, Spec{ID: "d", DependsOn: []string{"c"}})
	if _, err := s.AddDependency("cycle", "a", "d"); !errors.Is(err, ErrCycle) {
		t.Fatal(err)
	}
	if q := s.Ready(); len(q) != 1 || q[0].ID != "a" {
		t.Fatal(q)
	}
	a := start(t, s, "a")
	if _, err := s.AddDependency("move", "a", "b"); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	_, err := s.Finish("end", "a", a.Active().Lease, Permanent, "refused")
	must(t, err)
	for _, e := range s.Queue() {
		if e.ID != "b" && !strings.Contains(e.Reason, "未成功") {
			t.Fatal(e)
		}
	}
	// Pressure holds new starts only while something of ours runs.
	submit(t, s, Spec{ID: "held"})
	s.SetPressure("内存不足")
	if len(s.Ready()) != 2 {
		t.Fatal("pressure stopped all work", s.Queue())
	}
	b := start(t, s, "b")
	if len(s.Ready()) != 0 || s.Queue()[0].Reason == "" {
		t.Fatal("pressure", s.Queue())
	}
	s.SetPressure("")
	_, err = s.Cancel("b-stop", b.ID)
	must(t, err)
	_, err = s.Cancel("held-stop", "held")
	must(t, err)
	submit(t, s, Spec{ID: "old", Priority: -10})
	*now = now.Add(21 * time.Minute)
	submit(t, s, Spec{ID: "urgent", Priority: 10})
	if q := s.Ready(); q[0].ID != "old" {
		t.Fatal(q)
	}
}

func TestLimitsBudgetClock(t *testing.T) {
	s, now := fixture(t)
	spec := Spec{ID: "a", Workspace: "w", Device: "d", Bot: "bot", Executor: "x", Card: "a", TokensPerCard: 10}
	submit(t, s, spec)
	spec.ID = "b"
	spec.Card = "b"
	spec.Timeout = time.Second
	submit(t, s, spec)
	a := start(t, s, "a")
	for i, l := range []Limits{{Global: 1}, {Device: 1}, {Workspace: 1}, {Bot: 1}, {Executor: 1}} {
		must(t, s.Configure(fmt.Sprint(i), l))
		if _, err := s.Claim("blocked", "b", "w"); !errors.Is(err, ErrNotReady) {
			t.Fatal(l, err)
		}
	}
	spec.ID = "c"
	spec.Card = "c"
	spec.CardsPerDay = 1
	submit(t, s, spec)
	for _, key := range []string{"delta", "delta", "delta2"} {
		v, err := s.Heartbeat(key, "a", a.Active().Lease, 5)
		must(t, err)
		if key == "delta" && v.Tokens != 5 || key == "delta2" && v.State != Human {
			t.Fatal(v)
		}
	}
	b := start(t, s, "b")
	*now = now.Add(time.Second)
	v, err := s.Reap("timeout", "b", b.Active().Lease)
	must(t, err)
	if v.Runs[0].Failure != Timeout || len(s.Ready()) != 0 {
		t.Fatal(v)
	}
	*now = now.Add(24 * time.Hour)
	if len(s.Ready()) != 2 {
		t.Fatal(s.Queue())
	}
}

func TestConcurrentClaimAndEvents(t *testing.T) {
	s, _ := fixture(t)
	ch, unsub := s.Subscribe(128)
	defer unsub()
	must(t, s.Configure("limit", Limits{Global: 3}))
	var n atomic.Int32
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			id := fmt.Sprint(i)
			if _, err := s.Submit("new/"+id, Spec{ID: id}); err != nil {
				t.Error(err)
			}
			if _, err := s.Claim("claim/"+id, id, "w"); err == nil {
				n.Add(1)
			} else if !errors.Is(err, ErrNotReady) {
				t.Error(err)
			}
			s.Queue()
		})
	}
	wg.Wait()
	if n.Load() != 3 || len(ch) != 44 {
		t.Fatal(n.Load(), len(ch))
	}
}

func TestRandomTransitions(t *testing.T) {
	s, now := fixture(t)
	rng := rand.New(rand.NewSource(42))
	must(t, s.Configure("limits", Limits{Global: 4, Workspace: 2}))
	for i := range 48 {
		submit(t, s, Spec{ID: fmt.Sprint(i), Workspace: fmt.Sprint(i % 3), Folder: fmt.Sprint(i % 7)})
	}
	for i := range 500 {
		*now = now.Add(2 * time.Second)
		id := fmt.Sprint(rng.Intn(48))
		key := fmt.Sprint(i)
		a, _ := s.Get(id)
		switch rng.Intn(8) {
		case 0:
			s.Cancel(key, id)
		case 1:
			s.AddDependency(key, id, fmt.Sprint(rng.Intn(48)))
		case 2:
			s.Finish(key, id, a.Active().Lease, Transient, "")
		case 3:
			s.Finish(key, id, a.Active().Lease, Success, "")
		case 4:
			s.Reap(key, id, a.Active().Lease)
		default:
			s.Claim(key, id, "w")
		}
		used, folders := map[string]int{}, map[string]int{}
		for _, v := range s.List("") {
			if v.State != Running {
				continue
			}
			used[v.Workspace]++
			folders[v.Folder]++
			if len(folders) > 4 || used[v.Workspace] > 2 || folders[v.Folder] > 1 || v.Active().Lease == "" {
				t.Fatal(i, v)
			}
			for _, dep := range v.DependsOn {
				if p, _ := s.Get(dep); p.State != Succeeded {
					t.Fatal(i, v, p)
				}
			}
		}
	}
}

// Every mutation has exactly one append and sync. Replay a crash at the
// start, inside the checksum/body, before the commit byte, and after each
// complete append (including the window before in-memory publication).
func TestTornJournal(t *testing.T) {
	s, now := fixture(t)
	path := s.log.Name()
	must(t, s.Configure("cfg", Limits{Global: 2}))
	submit(t, s, Spec{ID: "a", Payload: "irreducible\ntext"})
	submit(t, s, Spec{ID: "b"})
	_, err := s.AddDependency("dep", "b", "a")
	must(t, err)
	a := start(t, s, "a")
	_, err = s.BindFolder("bind", "a", a.Active().Lease, "work")
	must(t, err)
	_, err = s.Place("place", "a", a.Active().Lease, "other", "code")
	must(t, err)
	_, err = s.MarkSent("sent", "a", a.Active().Lease)
	must(t, err)
	_, err = s.Park("park", "a", a.Active().Lease, true)
	must(t, err)
	_, err = s.Park("unpark", "a", a.Active().Lease, false)
	must(t, err)
	_, err = s.Adopt("adopt", "a", a.Active().Lease)
	must(t, err)
	_, err = s.Heartbeat("beat", "a", a.Active().Lease, 2)
	must(t, err)
	*now = now.Add(time.Minute)
	_, err = s.Reap("lost", "a", a.Active().Lease)
	must(t, err)
	*now = now.Add(time.Minute)
	a = start(t, s, "a")
	_, err = s.Finish("done", "a", a.Active().Lease, Success, "ok")
	must(t, err)
	_, err = s.Cancel("stop", "b")
	must(t, err)
	must(t, s.Close())
	data, err := os.ReadFile(path)
	must(t, err)
	offset := 0
	for i, line := range bytes.SplitAfter(data, []byte{'\n'}) {
		if len(line) == 0 {
			break
		}
		for _, cut := range []int{0, 4, len(line) / 2, len(line) - 1, len(line)} {
			must(t, os.WriteFile(path, data[:offset+cut], 0600))
			r := openTest(t, path, now)
			want := i
			if cut == len(line) {
				want++
			}
			if len(r.receipts) != want {
				t.Fatal(i, cut, r.seq)
			}
			submit(t, r, Spec{ID: "check"})
			must(t, r.Close())
			r = openTest(t, path, now)
			if len(r.receipts) != want+1 {
				t.Fatal("append after recovery")
			}
			must(t, r.Close())
		}
		offset += len(line)
	}
	data[20] ^= 1
	must(t, os.WriteFile(path, data, 0600))
	if _, err := Open(path, Options{}); err == nil {
		t.Fatal("silently ignored corruption")
	}
}

func TestPlacementFairnessAndFences(t *testing.T) {
	s, _ := fixture(t)
	must(t, s.Configure("limits", Limits{Device: 1}))
	submit(t, s, Spec{ID: "a", Device: "first", Bot: "one"})
	submit(t, s, Spec{ID: "b", Device: "second", Bot: "one"})
	submit(t, s, Spec{ID: "c", Device: "third", Bot: "two"})
	a := start(t, s, "a")
	if s.Ready()[0].ID != "c" {
		t.Fatal(s.Queue())
	}
	c := start(t, s, "c")
	if _, err := s.Place("move", "a", a.Active().Lease, "third", ""); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	if v, _ := s.Get("a"); v.Device != "first" {
		t.Fatal(v)
	}
	_, err := s.Cancel("cancel-c", "c")
	must(t, err)
	if err = s.CheckLease("c", c.Active().Lease); !errors.Is(err, ErrLease) {
		t.Fatal(err)
	}
	_, err = s.Place("move", "a", a.Active().Lease, "third", "index")
	must(t, err)
}

func TestFolderDependencyCycle(t *testing.T) {
	s, _ := fixture(t)
	submit(t, s, Spec{ID: "a", Folder: "common"})
	submit(t, s, Spec{ID: "b", Folder: "common"})
	if _, err := s.AddDependency("dep", "a", "b"); !errors.Is(err, ErrCycle) {
		t.Fatal(err)
	}
}

func TestParentLeaseAdmission(t *testing.T) {
	s, _ := fixture(t)
	must(t, s.Configure("limit", Limits{Global: 1, Bot: 1}))
	submit(t, s, Spec{ID: "parent", Bot: "a"})
	p := start(t, s, "parent")
	submit(t, s, Spec{ID: "child", Bot: "a", ParentLease: p.Active().Lease})
	if len(s.Ready()) != 1 {
		t.Fatal(s.Queue())
	}
	_, err := s.Cancel("stop", "parent")
	must(t, err)
	if _, err = s.Claim("late", "child", "worker"); !errors.Is(err, ErrNotReady) || !s.Queue()[0].Orphaned {
		t.Fatal(s.Queue(), err)
	}
}
