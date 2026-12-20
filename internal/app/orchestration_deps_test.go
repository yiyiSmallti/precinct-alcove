package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

func (r *orchRig) blockedBy(lead, task string) []any {
	r.t.Helper()
	for _, t := range r.ok(lead, "orchestration task-list")["tasks"].([]any) {
		if t := t.(map[string]any); t["id"] == task {
			return t["blockedBy"].([]any)
		}
	}
	r.t.Fatalf("no task %s", task)
	return nil
}

// Dependencies are added and taken back after the tasks were made; a loop
// is refused, and the graph shows the layers.
func TestTaskDependCLI(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "依赖")
	a := at(r.ok(lead, "orchestration task-create", "spec", "甲"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "乙"), "task", "id").(string)
	c := at(r.ok(lead, "orchestration task-create", "spec", "丙"), "task", "id").(string)

	r.ok(lead, "orchestration task-depend", "task", b, "on", a)
	r.ok(lead, "orchestration task-depend", "task", c, "on", a+","+b)
	r.ok(lead, "orchestration task-depend", "task", c, "on", b) // the same again
	if got := r.statusOf(lead, b); got != statusPending {
		t.Fatalf("b = %s", got)
	}
	if got := r.blockedBy(lead, c); len(got) != 2 {
		t.Fatalf("c blocked by %v", got)
	}
	r.refused("dependency_cycle", lead, "orchestration task-depend", "task", a, "on", c)
	r.refused("dependency_cycle", lead, "orchestration task-depend", "task", a, "on", a)
	r.refused("task_not_found", lead, "orchestration task-depend", "task", a, "on", "task_nope")

	g := r.ok(lead, "orchestration task-graph")
	layers := g["layers"].([]any)
	if len(layers) != 3 || len(g["edges"].([]any)) != 3 {
		t.Fatalf("graph = %v", g)
	}
	if text := g["text"].(string); !strings.Contains(text, "第 3 层") || !strings.Contains(text, "← "+a) {
		t.Fatal(text)
	}

	r.ok(lead, "orchestration task-undepend", "task", c, "on", b)
	r.ok(lead, "orchestration task-update", "task", a, "status", "completed")
	if got := r.statusOf(lead, c); got != statusReady {
		t.Fatalf("c = %s after its last prerequisite was done", got)
	}
	if got := r.blockedBy(lead, b); len(got) != 0 {
		t.Fatalf("b blocked by %v", got)
	}
	r.refused("task_settled", lead, "orchestration task-depend", "task", a, "on", b)
}

// A worker queued before an edge was added waits for it, and starts by
// itself once the prerequisite is done.
func TestQueuedWorkerWaitsForNewDependency(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "后加")
	a := at(r.ok(lead, "orchestration task-create", "spec", "先"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "后", "deps", a), "task", "id").(string)
	c := at(r.ok(lead, "orchestration task-create", "spec", "新的前置"), "task", "id").(string)
	d := r.start(lead, "task", b)
	r.ok(lead, "orchestration task-depend", "task", b, "on", c)
	r.ok(lead, "orchestration task-update", "task", a, "status", "completed")
	r.quiet()
	if got := r.lastOf(b); got.t.State != sched.Queued {
		t.Fatalf("started before its new prerequisite: %s", got.t.State)
	}
	got := at(r.ok(lead, "orchestration worker-show", "dispatch", d["id"].(string)), "dispatch").(map[string]any)
	if got["reason"] != "等待前置任务完成" {
		t.Fatalf("reason = %v", got["reason"])
	}
	r.ok(lead, "orchestration task-update", "task", c, "status", "completed")
	sid := d["session"].(string)
	r.eventually("it starts once done", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
	r.refused("task_dispatched", lead, "orchestration task-depend", "task", b, "on", a)
}

// Taking back a failed prerequisite lets a queued worker go on.
func TestUndependFailedPrerequisite(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "失败")
	a := at(r.ok(lead, "orchestration task-create", "spec", "会失败"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "后", "deps", a), "task", "id").(string)
	d := r.start(lead, "task", b)
	r.ok(lead, "orchestration task-update", "task", a, "status", "failed")
	r.quiet()
	if got := r.lastOf(b); got.t.State != sched.Queued {
		t.Fatal("started after a failed prerequisite")
	}
	r.ok(lead, "orchestration task-undepend", "task", b, "on", a)
	sid := d["session"].(string)
	r.eventually("it starts", func() bool { r.step(); return len(r.term.get(sid).sent) == 1 })
}

// The board shows who holds a task, offers the others (marking those that
// would loop), refuses a loop, and starts a waiting task on its own.
func TestBoardDependencies(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	r.ok(lead, "orchestration run-create", "objective", "看板")
	a := at(r.ok(lead, "orchestration task-create", "spec", "甲"), "task", "id").(string)
	b := at(r.ok(lead, "orchestration task-create", "spec", "乙"), "task", "id").(string)
	r.step()

	if err := r.a.EditOrchestrationDep(b, a, false); err != nil {
		t.Fatal(err)
	}
	deps, ok := r.a.OrchestrationDeps(b)
	if !ok || len(deps.BlockedBy) != 1 || deps.BlockedBy[0].ID != a || !deps.Editable || !deps.AutoStart {
		t.Fatalf("b's deps = %+v", deps)
	}
	if len(deps.Graph) != 2 || deps.Graph[1][0].ID != b {
		t.Fatalf("graph = %+v", deps.Graph)
	}
	other, _ := r.a.OrchestrationDeps(a)
	i := slices.IndexFunc(other.Candidates, func(d OrchDep) bool { return d.ID == b })
	if i < 0 || !other.Candidates[i].Cycle || len(other.Dependents) != 1 {
		t.Fatalf("a's deps = %+v", other)
	}
	if err := r.a.EditOrchestrationDep(a, b, false); !errors.Is(err, ErrDepCycle) {
		t.Fatalf("loop: %v", err)
	}

	if err := r.a.AutoStartOrchestrationTask(b); err != nil {
		t.Fatal(err)
	}
	d := r.lastOf(b)
	if d.t.State != sched.Queued || d.Job.Agent == "" {
		t.Fatalf("queued = %+v", d)
	}
	if deps, _ := r.a.OrchestrationDeps(b); deps.AutoStart {
		t.Fatal("offered to start it twice")
	}
	r.quiet()
	if r.lastOf(b).t.State != sched.Queued {
		t.Fatal("started before its prerequisite")
	}
	r.ok(lead, "orchestration task-update", "task", a, "status", "completed")
	r.eventually("it starts by itself", func() bool { r.step(); return r.lastOf(b).t.State != sched.Queued })
	if err := r.a.EditOrchestrationDep(b, a, true); !errors.Is(err, ErrDepLocked) {
		t.Fatalf("changed a started task: %v", err)
	}
}
