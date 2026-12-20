package sched

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// Entry describes a queue snapshot. Position is one-based in scheduling
// order, including blocked jobs. Reason is empty iff eligible right now.
type Entry struct {
	Task
	Position int
	Reason   string
	Orphaned bool // the parent lease has expired or ended, so the owner should cancel
}

func bySeq(a, b Task) int { return cmp.Compare(a.Sequence, b.Sequence) }
func group(t Task) string {
	if t.Bot != "" {
		return "bot/" + t.Bot
	}
	if t.Workspace != "" {
		return "ws/" + t.Workspace
	}
	return "device/" + t.Device
}

// Queue sorts by priority plus one aging point per minute. Priorities
// are clamped so even a continuous stream of urgent jobs cannot starve
// an older job. Equal scores rotate least-recently served groups first.
//
// Besides queued tasks it lists running ones that wait for a place (Want).
func (s *Scheduler) Queue() []Entry {
	s.view.RLock()
	defer s.view.RUnlock()
	now := s.opt.Now()
	var out []Entry
	for id := range s.active {
		t := s.tasks[id]
		switch {
		case t.Record || t.Gate:
			continue
		case t.State == Queued:
			out = append(out, Entry{Task: t.clone(), Reason: s.reason(t, now), Orphaned: !s.parentLive(t, now)})
		case t.Want != nil:
			out = append(out, Entry{Task: t.clone(), Reason: s.capacity(wanting(t))})
		default:
			continue
		}
		if e := &out[len(out)-1]; s.fault != nil && e.Reason == "" {
			e.Reason = "排队记录写不进磁盘，恢复后继续"
		}
	}
	score := func(t Task) int { return max(-10, min(10, t.Priority)) + int(now.Sub(t.Created)/time.Minute) }
	slices.SortFunc(out, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(score(b.Task), score(a.Task)), cmp.Compare(s.last[group(a.Task)], s.last[group(b.Task)]), bySeq(a.Task, b.Task))
	})
	for i := range out {
		out[i].Position = i + 1
	}
	return out
}

// Ready returns runnable tasks in scheduling order. Readiness is not a
// reservation; re-read after each claim so new limits and fairness apply.
func (s *Scheduler) Ready() []Task {
	var out []Task
	for _, e := range s.Queue() {
		if e.Reason == "" && e.State == Queued {
			out = append(out, e.Task)
		}
	}
	return out
}

func (s *Scheduler) dependency(t Task) string {
	todo := slices.Clone(t.DependsOn)
	seen := map[string]bool{}
	asked := false
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		dep := s.tasks[id]
		switch dep.State {
		case Failed, Cancelled, Human:
			return "前置任务未成功，等待人工处理"
		case Queued:
			asked = asked || dep.Gate
			todo = append(todo, dep.DependsOn...)
		case Succeeded:
			delete(seen, id)
		}
	}
	if asked {
		return "等待问题得到回答"
	}
	if len(seen) > 0 {
		return "等待前置任务完成"
	}
	return ""
}

type dayKey struct{ bot, day string }

func (s *Scheduler) parentLive(t Task, now time.Time) bool {
	if t.ParentLease == "" {
		return true
	}
	for id := range s.active {
		v := s.tasks[id]
		if v.Active().Lease == t.ParentLease {
			return expired(v, now) == Success
		}
	}
	return false
}

func (s *Scheduler) reason(t Task, now time.Time) string {
	if t.Gate {
		return "等待回答"
	}
	if !s.parentLive(t, now) {
		return "上级任务已停止"
	}
	if why := s.dependency(t); why != "" {
		return why
	}
	if now.Before(t.RetryAt) {
		return "失败退避，" + t.RetryAt.Local().Format("15:04:05") + " 重试"
	}
	daily := s.charges[dayKey{t.Bot, now.Local().Format(time.DateOnly)}]
	for id := range s.active {
		other := s.tasks[id]
		if id != t.ID && t.Folder != "" && t.Folder == other.Folder && (other.State == Running || other.State == Queued && other.Sequence < t.Sequence) {
			return "同一文件夹或分支正在排队"
		}
	}
	if t.Card != "" && t.CardsPerDay > 0 && !daily[t.Card] && len(t.Runs) == 0 && len(daily) >= t.CardsPerDay {
		return "今日卡片额度已用完，明天继续"
	}
	return s.capacity(t)
}

// capacity is why t cannot take up work now, "" when it can.
//
// A task with an unfinished nested task holds its place while it waits for
// that one. If such places counted against nested tasks, two parents over a
// lowered limit would block each other's children for good. So a nested
// task waits only for tasks that end by themselves, and there is always one
// that can go on. Other tasks do count waiting parents.
func (s *Scheduler) capacity(t Task) string {
	nested := t.ParentLease != "" || t.Parent != ""
	_, parentHere := s.tasks[t.Parent]
	abroad := t.Parent != "" && !parentHere
	leases, parents := map[string]bool{}, map[string]bool{}
	if nested {
		for id := range s.active {
			v := s.tasks[id]
			leases[v.ParentLease], parents[v.Parent] = true, true
		}
	}
	var n Limits
	for id := range s.active {
		other := s.tasks[id]
		if id == t.ID || other.State != Running || !other.Parked.IsZero() {
			continue
		}
		// t itself is among the nested ones, so its own parent is skipped too.
		if nested && (leases[other.Active().Lease] || parents[id]) {
			continue
		}
		// The same across two hosts: a task of ours placed elsewhere may be
		// waiting for the very host whose work this is.
		if abroad && other.Device != t.Device {
			continue
		}
		n.Global++
		if t.Device != "" && t.Device == other.Device {
			n.Device++
		}
		if t.Workspace != "" && t.Workspace == other.Workspace {
			n.Workspace++
		}
		if t.Executor != "" && t.Executor == other.Executor {
			n.Executor++
		}
		if t.Bot != "" && t.Bot == other.Bot {
			n.Bot++
		}
	}
	full := func(used, limit int) bool { return limit > 0 && used >= limit }
	l := s.limits
	switch {
	// With nothing counted running, waiting would free nothing: the first
	// task still starts, so sustained pressure cannot stop all work.
	case s.pressure != "" && n.Global > 0:
		return s.pressure
	case full(n.Global, l.Global):
		return "已达到全局并发上限"
	case full(n.Device, l.Device):
		return "已达到设备并发上限"
	case full(n.Workspace, l.Workspace):
		return "已达到工作区并发上限"
	case full(n.Executor, l.Executor):
		return "已达到执行者并发上限"
	case full(n.Bot, l.Bot) || full(n.Bot, t.Concurrency):
		return "已达到 Bot 并发上限"
	}
	return ""
}

// wanting is t as it would go on where it asked to.
func wanting(t Task) Task {
	t.Device, t.Executor = cmp.Or(t.Want.Device, t.Device), cmp.Or(t.Want.Executor, t.Executor)
	return t
}

// Await is for a worker Place refused: the running task queues for the
// device and executor it needs (empty keeps the current one) under the same
// priority and fairness as new tasks, and shows in Queue with Want set. It
// is parked meanwhile, so it holds nothing another task could be waiting
// for. Once its Reason is empty the host calls Place with the wanted values.
// Both empty gives up waiting and goes on where the task was.
func (s *Scheduler) Await(key, id, lease, device, executor string) (Task, error) {
	return s.change(key, "await", id, []string{lease, device, executor}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		if device == "" && executor == "" {
			if t.Want == nil {
				return ErrState
			}
			s.settleIn(t, now)
			return nil
		}
		if t.Parked.IsZero() {
			t.Parked = now
		}
		t.Want = &Want{device, executor}
		return nil
	})
}

func (s *Scheduler) settleIn(t *Task, now time.Time) {
	t.Want = nil
	unpark(t, now)
	t.Runs[len(t.Runs)-1].Until = now.Add(s.opt.Lease)
}

// Place moves a live reservation to the device/executor selected by a
// worker after admission. Empty fields keep the current value. Only a
// dimension that changes is checked: a lowered limit or pressure never
// stops work already admitted. Refusal (ErrNotReady) retains the old
// reservation, allowing placement on another device or Await. A task that
// waits for a place enters like a new one, against every limit.
func (s *Scheduler) Place(key, id, lease, device, executor string) (Task, error) {
	return s.change(key, "place", id, []string{lease, device, executor}, func(t *Task, now time.Time) error {
		if err := check(*t, lease, now); err != nil {
			return err
		}
		if t.Want != nil {
			t.Want = &Want{device, executor}
			to := wanting(*t)
			if why := s.capacity(to); why != "" {
				return fmt.Errorf("%w: %s", ErrNotReady, why)
			}
			t.Device, t.Executor = to.Device, to.Executor
			s.settleIn(t, now)
			return nil
		}
		onDevice, onExecutor := 0, 0
		for other := range s.active {
			v := s.tasks[other]
			if other == id || v.State != Running || !v.Parked.IsZero() || t.ParentLease != "" && v.Active().Lease == t.ParentLease {
				continue
			}
			if v.Device == device {
				onDevice++
			}
			if v.Executor == executor {
				onExecutor++
			}
		}
		if device != "" && device != t.Device {
			if s.limits.Device > 0 && onDevice >= s.limits.Device {
				return fmt.Errorf("%w: 已达到设备并发上限", ErrNotReady)
			}
			t.Device = device
		}
		if executor != "" && executor != t.Executor {
			if s.limits.Executor > 0 && onExecutor >= s.limits.Executor {
				return fmt.Errorf("%w: 已达到执行者并发上限", ErrNotReady)
			}
			t.Executor = executor
		}
		return nil
	})
}
