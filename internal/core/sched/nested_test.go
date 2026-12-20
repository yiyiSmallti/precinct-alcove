package sched

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"
)

func child(t *testing.T, s *Scheduler, id string, parent Task, spec Spec) {
	t.Helper()
	spec.ID, spec.ParentLease = id, parent.Active().Lease
	submit(t, s, spec)
}

func ready(s *Scheduler) string {
	var ids []string
	for _, t := range s.Ready() {
		ids = append(ids, t.ID)
	}
	return strings.Join(ids, " ")
}

// Two parents over a limit, however they got there, must not wait for each
// other's place: each one's child would never start.
func TestParentsOverLimitDoNotBlockEachOther(t *testing.T) {
	for name, over := range map[string]func(s *Scheduler){
		"global":    func(s *Scheduler) { must(t, s.Configure("l", Limits{Global: 1})) },
		"device":    func(s *Scheduler) { must(t, s.Configure("l", Limits{Device: 1})) },
		"workspace": func(s *Scheduler) { must(t, s.Configure("l", Limits{Workspace: 1})) },
		"executor":  func(s *Scheduler) { must(t, s.Configure("l", Limits{Executor: 1})) },
		"bot":       func(s *Scheduler) { must(t, s.Configure("l", Limits{Bot: 1})) },
		"pressure":  func(s *Scheduler) { s.SetPressure("内存紧张") },
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := fixture(t)
			spec := Spec{Device: "d", Workspace: "w", Executor: "x", Bot: "b"}
			var parents []Task
			for _, id := range []string{"A", "B"} {
				spec.ID = id
				submit(t, s, spec)
				parents = append(parents, start(t, s, id))
			}
			over(s)
			child(t, s, "a1", parents[0], spec)
			if ready(s) != "" {
				t.Fatal("B works by itself, so a1 waits for it", s.Queue())
			}
			child(t, s, "b1", parents[1], spec)
			top := spec
			top.ID = "top"
			submit(t, s, top)
			if ready(s) != "a1 b1" {
				t.Fatal(s.Queue())
			}
			// The limit still holds among those that really work.
			a1 := start(t, s, "a1")
			if ready(s) != "" {
				t.Fatal(s.Queue())
			}
			_, err := s.Finish("a1", "a1", a1.Active().Lease, Success, "")
			must(t, err)
			_, err = s.Finish("A", "A", parents[0].Active().Lease, Success, "")
			must(t, err)
			start(t, s, "b1")
		})
	}
}

// The case from the review: A waits for an answer, B takes its place, A
// goes on without waiting for one.
func TestResumedParentOverLimit(t *testing.T) {
	s, _ := fixture(t)
	must(t, s.Configure("l", Limits{Global: 1}))
	submit(t, s, Spec{ID: "A"})
	submit(t, s, Spec{ID: "B"})
	a := start(t, s, "A")
	_, err := s.Park("park", "A", a.Active().Lease, true)
	must(t, err)
	b := start(t, s, "B")
	_, err = s.Park("resume", "A", a.Active().Lease, false)
	must(t, err)
	child(t, s, "a1", a, Spec{})
	child(t, s, "b1", b, Spec{})
	if ready(s) != "a1 b1" {
		t.Fatal(s.Queue())
	}
}

// A card handed out by a card, and a card's executor on another device.
func TestNestedByNameAndAbroad(t *testing.T) {
	s, _ := fixture(t)
	must(t, s.Configure("l", Limits{Global: 1}))
	submit(t, s, Spec{ID: "A", Device: "here"})
	a := start(t, s, "A")
	submit(t, s, Spec{ID: "sub", Parent: "A", Device: "here"})
	if ready(s) != "sub" {
		t.Fatal(s.Queue())
	}
	_, err := s.Finish("A", "A", a.Active().Lease, Success, "")
	must(t, err)
	if ready(s) != "sub" || s.Queue()[0].Orphaned {
		t.Fatal("a child card outlives its parent", s.Queue())
	}
	start(t, s, "sub")
	// Work for another host's card waits for what runs here, not for a
	// card of ours that is itself at work on that host.
	submit(t, s, Spec{ID: "guest", Parent: "card/other/1", Device: "here"})
	if ready(s) != "" {
		t.Fatal(s.Queue())
	}
	v, _ := s.Get("sub")
	_, err = s.Place("move", "sub", v.Active().Lease, "other", "")
	must(t, err)
	if ready(s) != "guest" {
		t.Fatal(s.Queue())
	}
}

func TestAwaitPlace(t *testing.T) {
	s, now := fixture(t)
	must(t, s.Configure("l", Limits{Executor: 1}))
	submit(t, s, Spec{ID: "A", Executor: "x", WallTime: time.Hour})
	submit(t, s, Spec{ID: "B", Executor: "y"})
	a, b := start(t, s, "A"), start(t, s, "B")
	la, lb := a.Active().Lease, b.Active().Lease
	if _, err := s.Place("p", "A", la, "", "y"); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	_, err := s.Await("wait", "A", la, "", "y")
	must(t, err)
	q := s.Queue()
	if len(q) != 1 || q[0].Want == nil || q[0].Position != 1 || !strings.Contains(q[0].Reason, "执行者") || ready(s) != "" {
		t.Fatal(q)
	}
	// Both want what the other has: whoever waits holds nothing.
	_, err = s.Place("swap", "B", lb, "", "x")
	must(t, err)
	*now = now.Add(10 * time.Hour) // waiting is no work, and no lapse
	if _, err = s.Park("unpark", "A", la, false); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if q = s.Queue(); len(q) != 1 || q[0].Reason != "" {
		t.Fatal(q)
	}
	must(t, s.Close())
	s = openTest(t, s.path, now)
	v, err := s.Place("enter", "A", la, "", "y")
	must(t, err)
	if v.Want != nil || !v.Parked.IsZero() || v.Executor != "y" || s.CheckLease("A", la) != nil || len(s.Queue()) != 0 {
		t.Fatal(v)
	}
	// Giving up goes on where it was.
	_, err = s.Await("again", "A", la, "", "x")
	must(t, err)
	v, err = s.Await("never mind", "A", la, "", "")
	must(t, err)
	if v.Want != nil || !v.Parked.IsZero() || v.Executor != "y" {
		t.Fatal(v)
	}
}

// Whatever the limits do, something can always go on: a blocked task is
// behind one that runs and waits for nobody.
func TestNestedTasksAlwaysFinish(t *testing.T) {
	for seed := range int64(40) {
		rng := rand.New(rand.NewSource(seed))
		s, now := fixture(t)
		pick := func(names ...string) string { return names[rng.Intn(len(names))] }
		spec := func() Spec {
			return Spec{Device: pick("d", "e"), Workspace: pick("v", "w"), Executor: pick("x", "y"), Bot: pick("p", "q")}
		}
		left := map[string]int{} // children each parent still starts, one at a time
		for i := range 8 {
			v := spec()
			v.ID = fmt.Sprint("P", i)
			submit(t, s, v)
			left[v.ID] = 1 + rng.Intn(3)
		}
		n := 0
		for step := 0; ; step++ {
			if step > 3000 {
				t.Fatal("seed", seed, "no end", s.Queue())
			}
			*now = now.Add(time.Second)
			key := fmt.Sprint("s", step)
			if rng.Intn(10) == 0 {
				must(t, s.Configure(key+"l", Limits{Global: rng.Intn(3), Device: rng.Intn(3), Workspace: rng.Intn(3), Executor: rng.Intn(3), Bot: rng.Intn(3)}))
				s.SetPressure(pick("", "内存紧张"))
			}
			running := s.RunningTasks("")
			waits := map[string]bool{}
			for _, v := range s.List("") {
				if v.State == Queued || v.State == Running {
					waits[v.ParentLease] = true
				}
			}
			free := 0
			for _, v := range running {
				lease := v.Active().Lease
				_, err := s.Heartbeat(key+v.ID, v.ID, lease, 0)
				must(t, err)
				if waits[lease] || v.Want != nil {
					continue
				}
				free++
				if rng.Intn(2) == 0 {
					continue
				}
				if left[v.ID] > 0 {
					c := spec()
					if _, err := s.Place(key+"place"+v.ID, v.ID, lease, c.Device, c.Executor); errors.Is(err, ErrNotReady) {
						_, err = s.Await(key+"wait"+v.ID, v.ID, lease, c.Device, c.Executor)
						must(t, err)
						continue
					}
					n++
					child(t, s, fmt.Sprint("c", n), v, c)
					left[v.ID]--
					continue
				}
				_, err = s.Finish(key+"end"+v.ID, v.ID, lease, Success, "")
				must(t, err)
			}
			open := 0
			for _, e := range s.Queue() {
				if e.Reason != "" {
					continue
				}
				open++
				if e.Want != nil {
					s.Place(key+"enter"+e.ID, e.ID, e.Active().Lease, e.Want.Device, e.Want.Executor)
				} else {
					s.Claim(key+"claim"+e.ID, e.ID, "w")
				}
			}
			if len(running) == 0 && len(s.Queue()) == 0 {
				break
			}
			if free == 0 && open == 0 {
				t.Fatal("seed", seed, "everything waits", s.Limits(), s.Queue())
			}
		}
	}
}

// A write that fails takes nothing with it: the next one after the disk is
// back succeeds, without a restart.
func TestDiskFailurePasses(t *testing.T) {
	s, now := fixture(t)
	submit(t, s, Spec{ID: "a", Payload: "text"})
	a := start(t, s, "a")
	readOnly := func() {
		f, err := os.Open(s.path)
		must(t, err)
		s.mu.Lock()
		s.log.Close()
		s.log = f
		s.mu.Unlock()
	}
	readOnly()
	must(t, os.Chmod(s.path, 0400))
	if f, err := os.OpenFile(s.path, os.O_RDWR, 0); err == nil {
		f.Close()
		t.Skip("runs as root")
	}
	for range 2 {
		if _, err := s.Submit("new/b", Spec{ID: "b"}); !errors.Is(err, ErrStorage) {
			t.Fatal(err)
		}
	}
	err := s.Recover("probe")
	if !errors.Is(err, ErrStorage) || s.Fault() == nil || s.CheckLease("a", a.Active().Lease) != nil || len(s.Queue()) != 0 {
		t.Fatal(err, s.Fault())
	}
	must(t, os.Chmod(s.path, 0600))
	// Half of a failed record is on disk.
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	f.WriteString("1234abcd {\"Version\":1")
	f.Close()
	must(t, s.Configure("l", Limits{Global: 1}))
	must(t, s.Recover("unneeded"))
	submit(t, s, Spec{ID: "b"})
	if s.Fault() != nil || len(s.Queue()) != 1 {
		t.Fatal(s.Fault(), s.Queue())
	}
	// Replays read the repaired file.
	if v, err := s.Submit("new/a", Spec{ID: "a", Payload: "text"}); err != nil || v.State != Queued {
		t.Fatal(v, err)
	}
	// One bad handle alone is mended within the same call or the next.
	readOnly()
	s.Recover("x")
	if _, err = s.Submit("new/c", Spec{ID: "c"}); errors.Is(err, ErrStorage) {
		submit(t, s, Spec{ID: "c"})
	}
	before := state(s)
	must(t, s.Close())
	s = openTest(t, s.path, now)
	after := state(s)
	if fmt.Sprint(before["tasks"]) != fmt.Sprint(after["tasks"]) || fmt.Sprint(before["limits"]) != fmt.Sprint(after["limits"]) {
		t.Fatal(before, after)
	}
}

// What a user interface calls answers while the disk is busy.
func TestReadersDoNotWaitForTheDisk(t *testing.T) {
	s, _ := fixture(t)
	submit(t, s, Spec{ID: "a", Kind: "k", Workspace: "w", Session: "s"})
	s.mu.Lock() // as write holds it through fsync and compaction
	defer s.mu.Unlock()
	done := make(chan bool)
	go func() {
		s.Queue()
		s.Ready()
		s.List("")
		s.RunningTasks("")
		s.Get("a")
		s.Limits()
		s.Fault()
		s.SetPressure("x")
		_, stop := s.Subscribe(1)
		stop()
		done <- s.SessionQueued("k", "w", "s")
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("not queued")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a reader waits for the writer")
	}
}

// The owner takes back a record a follower has read already.
func TestViewSurvivesWithdrawnRecord(t *testing.T) {
	s, _ := fixture(t)
	submit(t, s, Spec{ID: "a"})
	v, err := View(s.path, Options{Now: s.opt.Now})
	must(t, err)
	defer v.Close()
	good := s.offset
	submit(t, s, Spec{ID: "lost"})
	_, err = v.Refresh()
	must(t, err)
	must(t, s.Close())
	must(t, os.Truncate(s.path, good))
	o, err := Open(s.path, s.opt)
	must(t, err)
	defer o.Close()
	submit(t, o, Spec{ID: "a much longer name than the one that was taken back"})
	submit(t, o, Spec{ID: "c"})
	_, err = v.Refresh()
	must(t, err)
	if _, ok := v.Get("lost"); ok || len(v.List("")) != 3 {
		t.Fatal(v.List(""))
	}
}
