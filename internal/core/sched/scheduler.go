// Package sched is the single-writer task journal and admission controller.
// A host owns one Scheduler. Producers namespace both task IDs and request
// keys (e.g. "mail/<peer>/<message>"). Mutations are serialized, synced and
// only then published. Repeating a committed key with identical arguments
// returns the original snapshot, not permission to repeat external effects.
//
// Submit -> [AddDependency] -> Ready -> Claim -> Heartbeat -> Finish.
// Workers must keep the lease returned by Claim; never fetch a newer one
// to submit an old result. The host periodically calls Reap. A restart
// retains live leases until renewed or expired. External work is at-least-once:
// use the stable task ID for deduplication at the destination.
package sched

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

type State string

const (
	Queued    State = "queued" // includes dependency, capacity and retry waits
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Human     State = "human" // terminal; explicit intervention requires a new ID
)

type Failure string

const (
	Success   Failure = ""
	Transient Failure = "transient"
	Lost      Failure = "lost"
	// Interrupted is a run the host itself cut short (it quit or restarted).
	// It retries like Lost, but says nothing about the task and so does not
	// count towards the three failures, up to maxRuns runs in all.
	Interrupted Failure = "interrupted"
	Timeout     Failure = "timeout"
	Permanent   Failure = "permanent"
	Budget      Failure = "budget"
	Stopped     Failure = "cancelled"
)

const (
	maxFailures = 3
	maxRuns     = 10
)

var (
	ErrConflict = errors.New("调度请求键已用于其他操作")
	ErrState    = errors.New("任务状态不允许此操作")
	ErrNotReady = errors.New("任务尚未就绪")
	ErrLease    = errors.New("运行租约已失效")
	ErrCycle    = errors.New("任务依赖形成环路")
	ErrInvalid  = errors.New("调度参数无效")
)

// Limits apply independently to each nonempty dimension. Zero means
// unlimited. Reducing a limit never interrupts an existing worker.
// Timeout is the attempt limit a producer gives tasks that name none of
// their own; the scheduler itself enforces only Spec.Timeout.
type Limits struct {
	Global, Device, Workspace, Executor, Bot int
	Timeout                                  time.Duration `json:",omitempty"`
}

// Spec describes one logical job. Payload is opaque, local and durable;
// store references, never credentials. Kind routes work to a consumer.
// Folder is an optional strict FIFO mutex. A nonempty Card charges one
// distinct card per bot per local calendar day. Timeout is per attempt and
// retries; WallTime is a budget over all attempts and goes to Human. Neither
// counts time spent parked.
// A nested task has a parent that waits for it, so it must never wait for a
// task that itself waits for nested ones: neither its parent nor any other
// task with an unfinished nested task counts against it, only those that
// really work (see capacity). ParentLease names the parent's run, and the
// task is orphaned when that run ends. Parent names the parent task and
// lets the nested one outlive it; an ID unknown here is a parent on another
// host. A folder is never shared, not even with the parent.
type Spec struct {
	ID, Kind, Payload, Session               string
	Device, Workspace, Executor, Bot, Folder string
	Card, ParentLease, Parent                string
	Priority                                 int
	DependsOn                                []string
	Concurrency, CardsPerDay, TokensPerCard  int
	Timeout, WallTime                        time.Duration
	// Record marks a durable fact or decision others may depend on (a
	// mail, a gate, a node of a task graph), not work: it is never claimed,
	// holds no capacity and is left out of Queue. Settle ends it.
	Record bool `json:",omitempty"`
	// Gate marks a question: never claimed or listed in Queue, it holds its
	// dependents until Settle. Omitted when false so that receipts written
	// before this field still replay.
	Gate bool `json:",omitempty"`
}

// Dispatch is a worker assignment. Lease is unique even across restarts.
type Dispatch struct {
	Worker, Lease string
	Until         time.Time
}

// Run is an immutable attempt after Ended is set.
type Run struct {
	Dispatch
	Started, Ended time.Time
	Number         int
	Failure        Failure
	Result         string
	Tokens         int
	// Sent: work outside the journal may have begun (see MarkSent).
	Sent bool
	// Idle is the time this run spent parked, or with the host down.
	Idle time.Duration
}

// Want is where a running task asks to go on (see Await).
type Want struct{ Device, Executor string }

// Task snapshots are caller-owned. Runs are ordered oldest first.
type Task struct {
	Spec
	State            State
	Created, RetryAt time.Time
	// Updated is when the last mutation was recorded.
	Updated time.Time
	// Parked is set while a running task waits for a person or an
	// unreachable device (see Park).
	Parked   time.Time
	Want     *Want `json:",omitempty"`
	Sequence uint64
	Runs     []Run
	Tokens   int
}

func (t Task) clone() Task {
	t.Runs = slices.Clone(t.Runs)
	t.DependsOn = slices.Clone(t.DependsOn)
	if t.Want != nil {
		w := *t.Want
		t.Want = &w
	}
	return t
}

// Active returns the current assignment, or zero when not running.
func (t Task) Active() Dispatch {
	if t.State != Running {
		return Dispatch{}
	}
	return t.Runs[len(t.Runs)-1].Dispatch
}

type Options struct {
	Now            func() time.Time // defaults to time.Now
	Lease, Backoff time.Duration    // defaults: 1 minute, 1 second
	Retain         time.Duration    // finished tasks kept by compaction: 30 days, at least 2
}

// Scheduler is safe for concurrent use. Use Open, never copy it.
type Scheduler struct {
	// mu serializes mutations and is held while the disk works. view guards
	// what readers see and is held only for memory work, so a user
	// interface never waits for the disk. mu is taken before view.
	mu        sync.Mutex
	view      sync.RWMutex
	opt       Options
	path      string
	log, lock *os.File
	offset    int64 // end of the last applied record
	compactAt int64
	seen      os.FileInfo // the file a View last read
	dirty     bool        // the file may hold more than was applied (see repair)

	err         error // closed or read-only: final
	fault       error // the last write did not reach the disk: it may pass
	tasks       map[string]Task
	active      map[string]bool // bounded by pending + running, independent of history
	charges     map[dayKey]map[string]bool
	receipts    map[string]receipt
	seq         uint64
	limits      Limits
	pressure    string
	subscribers map[chan Event]bool
	last        map[string]uint64
}

func (s *Scheduler) Get(id string) (Task, bool) {
	s.view.RLock()
	defer s.view.RUnlock()
	t, ok := s.tasks[id]
	return t.clone(), ok
}

// List returns tasks of kind (empty selects all) in submission order.
func (s *Scheduler) List(kind string) []Task {
	s.view.RLock()
	defer s.view.RUnlock()
	var out []Task
	for _, t := range s.tasks {
		if kind == "" || t.Kind == kind {
			out = append(out, t.clone())
		}
	}
	slices.SortFunc(out, bySeq)
	return out
}

// SessionQueued is a cheap UI lookup. It avoids ranking all candidates
// and parsing stored prompt bodies for each visible workspace row.
func (s *Scheduler) SessionQueued(kind, workspace, session string) bool {
	s.view.RLock()
	defer s.view.RUnlock()
	for id := range s.active {
		t := s.tasks[id]
		if t.State == Queued && t.Kind == kind && t.Workspace == workspace && t.Session == session {
			return true
		}
	}
	return false
}

// RunningTasks is the live subset for host reconciliation, independent
// of the number of historic tasks. Empty kind selects every consumer.
func (s *Scheduler) RunningTasks(kind string) []Task {
	s.view.RLock()
	defer s.view.RUnlock()
	var out []Task
	for id := range s.active {
		t := s.tasks[id]
		if t.State == Running && (kind == "" || t.Kind == kind) {
			out = append(out, t.clone())
		}
	}
	slices.SortFunc(out, bySeq)
	return out
}

// CheckLease validates worker authority without extending the deadline.
// Mutations still recheck it under the writer lock.
func (s *Scheduler) CheckLease(id, lease string) error {
	s.view.RLock()
	defer s.view.RUnlock()
	if s.err != nil {
		return s.err
	}
	return check(s.tasks[id], lease, s.opt.Now())
}

func (s *Scheduler) Limits() Limits {
	s.view.RLock()
	defer s.view.RUnlock()
	return s.limits
}

// Configure persists limits alongside receipts, leaving prior settings
// intact in the journal. It does not modify the user's settings JSON.
func (s *Scheduler) Configure(key string, limits Limits) error {
	if min(limits.Global, limits.Device, limits.Workspace, limits.Executor, limits.Bot) < 0 || limits.Timeout < 0 {
		return ErrInvalid
	}
	_, err := s.write(key, "configure", limits, func(now time.Time, r *record) error { r.Limits = &limits; return nil })
	return err
}

// SetPressure is a transient host observation, never restored at boot.
// An empty reason resumes admission. Running tasks are unaffected.
func (s *Scheduler) SetPressure(reason string) {
	s.view.Lock()
	defer s.view.Unlock()
	if reason != s.pressure {
		s.pressure = reason
		s.emit(Event{Seq: s.seq, Op: "pressure", Reason: reason})
	}
}

func (s *Scheduler) Submit(key string, spec Spec) (Task, error) {
	return s.write(key, "submit", spec, func(now time.Time, r *record) error {
		if spec.ID == "" || spec.Timeout < 0 || spec.WallTime < 0 || min(spec.Concurrency, spec.CardsPerDay, spec.TokensPerCard) < 0 {
			return ErrInvalid
		}
		if _, ok := s.tasks[spec.ID]; ok {
			return ErrState
		}
		for _, id := range spec.DependsOn {
			if id == spec.ID {
				return ErrCycle
			}
			if _, ok := s.tasks[id]; !ok {
				return ErrInvalid
			}
		}
		t := Task{Spec: spec, State: Queued, Created: now, Sequence: s.seq + 1}
		r.Task = t.clone()
		return nil
	})
}

// AddDependency requires both tasks to exist and the dependent to be
// unstarted. Failed/cancelled prerequisites keep dependents visibly
// blocked (including transitive ones), never implicitly successful.
func (s *Scheduler) AddDependency(key, id, prerequisite string) (Task, error) {
	return s.change(key, "depend", id, prerequisite, func(t *Task, now time.Time) error {
		pre, ok := s.tasks[prerequisite]
		// A question can also hold a task that waits for its next attempt.
		if t.State != Queued || len(t.Runs) > 0 && !pre.Gate && !pre.Record {
			return ErrState
		}
		if !ok {
			return ErrInvalid
		}
		seen := map[string]bool{}
		todo := []string{prerequisite}
		for len(todo) > 0 {
			n := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if n == id {
				return ErrCycle
			}
			if !seen[n] {
				seen[n] = true
				dep := s.tasks[n]
				todo = append(todo, dep.DependsOn...)
				// Folder FIFO also creates implicit predecessor edges.
				if dep.Folder != "" && dep.State == Queued {
					for candidate := range s.active {
						prev := s.tasks[candidate]
						if prev.Folder == dep.Folder && prev.Sequence < dep.Sequence {
							todo = append(todo, candidate)
						}
					}
				}
			}
		}
		if !slices.Contains(t.DependsOn, prerequisite) {
			t.DependsOn = append(t.DependsOn, prerequisite)
		}
		return nil
	})
}

// Claim atomically rechecks admission. Callers consume Ready in order;
// a stale read never overrides capacity, dependency or folder constraints.
func (s *Scheduler) Claim(key, id, worker string) (Task, error) {
	return s.change(key, "claim", id, worker, func(t *Task, now time.Time) error {
		if worker == "" {
			return ErrInvalid
		}
		if t.State != Queued {
			return ErrState
		}
		if t.Record {
			return ErrState
		}
		if t.Gate {
			why := s.reason(*t, now)
			if why == "" {
				why = "等待回答"
			}
			return fmt.Errorf("%w: %s", ErrNotReady, why)
		}
		if why := s.reason(*t, now); why != "" {
			return fmt.Errorf("%w: %s", ErrNotReady, why)
		}
		var b [16]byte
		rand.Read(b[:])
		t.Runs = append(t.Runs, Run{Number: len(t.Runs) + 1, Started: now, Dispatch: Dispatch{Worker: worker, Lease: hex.EncodeToString(b[:]), Until: now.Add(s.opt.Lease)}})
		t.State = Running
		t.RetryAt = time.Time{}
		return nil
	})
}

// Settle ends a Record in one step, by whom and with what result. Success
// lets its dependents go on and needs its own prerequisites done; Permanent
// and Stopped keep them blocked. A Gate may also be settled with just its
// answer: Settle(key, id, answer), which needs no place in the queue.
func (s *Scheduler) Settle(key, id string, args ...any) (Task, error) {
	switch len(args) {
	case 1:
		answer, ok := args[0].(string)
		if !ok {
			return Task{}, ErrInvalid
		}
		return s.change(key, "settle", id, answer, func(t *Task, now time.Time) error {
			if !t.Gate {
				return ErrInvalid
			}
			if t.State != Queued {
				return ErrState
			}
			t.State = Succeeded
			t.Runs = append(t.Runs, Run{Number: 1, Started: now, Ended: now, Result: answer})
			return nil
		})
	case 3:
		by, ok1 := args[0].(string)
		failure, ok2 := args[1].(Failure)
		result, ok3 := args[2].(string)
		if !ok1 || !ok2 || !ok3 {
			return Task{}, ErrInvalid
		}
		return s.change(key, "settle", id, []any{by, failure, result}, func(t *Task, now time.Time) error {
			if !t.Record || t.State != Queued {
				return ErrState
			}
			if by == "" || failure != Success && failure != Permanent && failure != Stopped {
				return ErrInvalid
			}
			if why := s.dependency(*t); failure == Success && why != "" {
				return fmt.Errorf("%w: %s", ErrNotReady, why)
			}
			t.Runs = append(t.Runs, Run{Number: 1, Started: now, Dispatch: Dispatch{Worker: by}})
			s.end(t, now, failure, result)
			return nil
		})
	default:
		return Task{}, ErrInvalid
	}
}

// worked is how long run i of t has been working, parked time excluded.
func worked(t Task, i int, now time.Time) time.Duration {
	r := t.Runs[i]
	end := r.Ended
	if end.IsZero() {
		if end = now; !t.Parked.IsZero() {
			end = t.Parked
		}
	}
	return max(0, end.Sub(r.Started)-r.Idle)
}

func expired(t Task, now time.Time) Failure {
	last := len(t.Runs) - 1
	if t.WallTime > 0 {
		var total time.Duration
		for i := range t.Runs {
			total += worked(t, i, now)
		}
		if total >= t.WallTime {
			return Budget
		}
	}
	if t.Timeout > 0 && worked(t, last, now) >= t.Timeout {
		return Timeout
	}
	if t.Parked.IsZero() && !now.Before(t.Runs[last].Until) {
		return Lost
	}
	return Success
}

func check(t Task, lease string, now time.Time) error {
	if t.State != Running || lease == "" || t.Active().Lease != lease || expired(t, now) != Success {
		return ErrLease
	}
	return nil
}

// Heartbeat charges a nonnegative usage delta exactly once per key.
// When the budget is exhausted the returned task is Human; the host must
// stop the worker. Use zero tokens for a pure renewal.
func (s *Scheduler) Heartbeat(key, id, lease string, tokens int) (Task, error) {
	return s.change(key, "heartbeat", id, []any{lease, tokens}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		if tokens < 0 || t.Tokens+tokens < t.Tokens {
			return ErrInvalid
		}
		t.Tokens += tokens
		run := &t.Runs[len(t.Runs)-1]
		run.Tokens += tokens
		run.Until = now.Add(s.opt.Lease)
		if t.TokensPerCard > 0 && t.Tokens >= t.TokensPerCard {
			s.end(t, now, Budget, "已达到每卡 token 上限")
		}
		return nil
	})
}

// Finish settles the current lease. Transient errors, timeouts, lost and
// interrupted workers retry, after Backoff then 2*Backoff. Three failures
// trip the breaker and hand the task to a person.
func (s *Scheduler) Finish(key, id, lease string, failure Failure, result string) (Task, error) {
	return s.change(key, "finish", id, []any{lease, failure, result}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		switch failure {
		case Success, Transient, Timeout, Lost, Interrupted, Budget, Permanent, Stopped:
		default:
			return ErrInvalid
		}
		s.end(t, now, failure, result)
		return nil
	})
}

func (s *Scheduler) end(t *Task, now time.Time, f Failure, result string) {
	t.Want = nil
	unpark(t, now)
	run := &t.Runs[len(t.Runs)-1]
	run.Ended, run.Failure, run.Result = now, f, result
	switch f {
	case Success:
		t.State = Succeeded
	case Stopped:
		t.State = Cancelled
	case Budget:
		t.State = Human
	case Permanent:
		t.State = Failed
	default:
		failures := 0
		for _, r := range t.Runs {
			if r.Failure != Interrupted {
				failures++
			}
		}
		if failures >= maxFailures || len(t.Runs) >= maxRuns {
			t.State = Human
		} else {
			t.State = Queued
			t.RetryAt = now.Add(s.opt.Backoff << max(0, failures-1))
		}
	}
}

func unpark(t *Task, now time.Time) {
	if !t.Parked.IsZero() {
		t.Runs[len(t.Runs)-1].Idle += max(0, now.Sub(t.Parked))
		t.Parked = time.Time{}
	}
}

// Park marks a running task as waiting for a person (an answer, an
// approval) or for an unreachable device. It keeps its lease and folder,
// but holds no capacity, its lease does not lapse and its clocks stop.
// Unparking renews the lease; capacity taken meanwhile is not awaited, so
// a limit can be exceeded until a task ends. Parking twice is ErrState, and
// so is either while the task waits for a place (Await).
func (s *Scheduler) Park(key, id, lease string, parked bool) (Task, error) {
	return s.change(key, "park", id, []any{lease, parked}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		if parked != t.Parked.IsZero() || t.Want != nil {
			return ErrState
		}
		if parked {
			t.Parked = now
			return nil
		}
		unpark(t, now)
		t.Runs[len(t.Runs)-1].Until = now.Add(s.opt.Lease)
		return nil
	})
}

// MarkSent records, before the fact, that this run is about to cause
// effects outside the journal. After a crash a run without it can simply
// be repeated; with it, the host must reconcile first.
func (s *Scheduler) MarkSent(key, id, lease string) (Task, error) {
	return s.change(key, "sent", id, lease, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		t.Runs[len(t.Runs)-1].Sent = true
		return nil
	})
}

// Adopt is for a host that was down or asleep: it extends a lease that may
// have lapsed meanwhile, for a worker that carries on by itself. The time
// since the last record does not count as work, so never call it for a host
// that kept running: a lease refused before its Until is out of time. The lease is still the
// task's latest, so no newer run can be overridden.
func (s *Scheduler) Adopt(key, id, lease string) (Task, error) {
	return s.change(key, "adopt", id, lease, func(t *Task, now time.Time) error {
		if t.State != Running || t.Active().Lease != lease {
			return ErrLease
		}
		run := &t.Runs[len(t.Runs)-1]
		if t.Parked.IsZero() {
			run.Idle += max(0, now.Sub(t.Updated))
		}
		run.Until = now.Add(s.opt.Lease)
		return nil
	})
}

// Interrupt is the other answer to a restart: the host knows the worker
// is gone with it. Unlike Finish it accepts a lease that has lapsed.
func (s *Scheduler) Interrupt(key, id, lease string, failure Failure, reason string) (Task, error) {
	return s.change(key, "interrupt", id, []any{lease, failure, reason}, func(t *Task, now time.Time) error {
		if t.State != Running || t.Active().Lease != lease {
			return ErrLease
		}
		if failure != Interrupted && failure != Permanent && failure != Stopped {
			return ErrInvalid
		}
		s.end(t, now, failure, reason)
		return nil
	})
}

// Cancel is the owner's operation, not a worker result. It invalidates
// the current lease immediately and prevents any subsequent claim.
func (s *Scheduler) Cancel(key, id string) (Task, error) {
	return s.change(key, "cancel", id, nil, func(t *Task, now time.Time) error {
		switch t.State {
		case Queued:
			t.State = Cancelled
		case Running:
			s.end(t, now, Stopped, "已取消")
		default:
			return ErrState
		}
		return nil
	})
}

// Reap is conditional on the supplied lease still being expired. It
// returns ErrNotReady before expiry and ErrLease for a different attempt.
func (s *Scheduler) Reap(key, id, lease string) (Task, error) {
	return s.change(key, "reap", id, lease, func(t *Task, now time.Time) error {
		if t.State != Running || t.Active().Lease != lease {
			return ErrLease
		}
		f := expired(*t, now)
		if f == Success {
			return ErrNotReady
		}
		reason := "执行者失联"
		switch f {
		case Timeout:
			reason = "运行超时"
		case Budget:
			reason = "已达到每卡运行时长上限"
		}
		s.end(t, now, f, reason)
		return nil
	})
}

// BindFolder resolves a provisional claim before the first prompt is
// sent. If a private layer fell back to a shared directory, relinquish
// the provisional assignment and rejoin FIFO atomically. No work ran.
func (s *Scheduler) BindFolder(key, id, lease, folder string) (Task, error) {
	return s.change(key, "folder", id, []string{lease, folder}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		if folder == "" || t.Folder != "" || t.Runs[len(t.Runs)-1].Tokens != 0 {
			return ErrState
		}
		t.Folder = folder
		for candidate := range s.active {
			v := s.tasks[candidate]
			if v.Folder == folder && (v.State == Running || v.State == Queued && v.Sequence < t.Sequence) {
				t.State = Queued
				t.Runs = t.Runs[:len(t.Runs)-1]
				break
			}
		}
		return nil
	})
}
