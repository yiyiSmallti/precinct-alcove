package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// Task dependencies of orchestration, as the board and the CLI change and
// show them. The scheduler keeps the edges: a task's own (a Record) and,
// while one waits, its queued dispatch's, so that it starts on its own as
// soon as its prerequisites are done.

// OrchDep is one task of a dependency list or graph.
type OrchDep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// Cycle is set on a candidate that already waits for the task, so
	// adding it would make a loop.
	Cycle bool `json:"cycle,omitempty"`
}

// OrchDeps is what the board shows of one task's dependencies.
type OrchDeps struct {
	Prereqs    []OrchDep `json:"prereqs"`
	BlockedBy  []OrchDep `json:"blockedBy"`
	Dependents []OrchDep `json:"dependents"`
	// Candidates are the run's other tasks that are not prerequisites yet.
	Candidates []OrchDep `json:"candidates,omitempty"`
	// Editable is false once the task ended or a worker is at it.
	Editable bool `json:"editable"`
	// AutoStart offers to queue a worker now that starts by itself once
	// the prerequisites are done.
	AutoStart bool `json:"autoStart,omitempty"`
	// Graph is the run's tasks by layer: each waits only for tasks of the
	// layers before it.
	Graph [][]OrchDep `json:"graph"`
	// Edges of Graph, prerequisite first.
	Edges [][2]string `json:"edges"`
}

// Why a dependency is refused; the board says these in its own words.
var (
	ErrDepCycle   = errors.New("dependency cycle")
	ErrDepLocked  = errors.New("dependency locked")
	ErrDepUnknown = errors.New("dependency unknown")
)

// taskDeps are the prerequisites of s that are tasks, not gates.
func (v *orchView) taskDeps(s *orchTaskState) []string {
	var out []string
	for _, id := range s.t.DependsOn {
		if v.byTask[id] != nil {
			out = append(out, id)
		}
	}
	return out
}

// blockedBy are the prerequisites of s that are not completed.
func (v *orchView) blockedBy(s *orchTaskState) []string {
	var out []string
	for _, id := range v.taskDeps(s) {
		if v.byTask[id].t.State != sched.Succeeded {
			out = append(out, id)
		}
	}
	return out
}

// reaches reports whether from waits, directly or not, for to.
func (v *orchView) reaches(from, to string) bool {
	seen := map[string]bool{}
	todo := []string{from}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if id == to {
			return true
		}
		if s := v.byTask[id]; s != nil && !seen[id] {
			seen[id] = true
			todo = append(todo, v.taskDeps(s)...)
		}
	}
	return false
}

func (v *orchView) dep(id string) OrchDep {
	s := v.byTask[id]
	return OrchDep{ID: id, Title: s.Title, Status: v.status(s)}
}

// depsLocked is why the task's dependencies cannot change now, nil when
// they can.
func (v *orchView) depsLocked(s *orchTaskState) error {
	if s.t.State != sched.Queued {
		return refuse("task_settled", "", "任务已经结束，前置不能再改")
	}
	if r, ok := v.run(s.Run); !ok || r.t.State != sched.Queued {
		return refuse("run_closed", "", "运行 %s 已经结束", s.Run)
	}
	if last, ok := s.last(); ok && last.t.State == sched.Running {
		return refuse("task_dispatched", "先等它汇报，或 worker-stop --dispatch "+last.ID, "执行者 %s 已经在做这个任务，前置挡不住它", last.ID)
	}
	return nil
}

// graph lays out the run's tasks in layers, and their edges.
func (v *orchView) graph(run string) ([][]OrchDep, [][2]string) {
	layer := map[string]int{}
	var depth func(id string, path map[string]bool) int
	depth = func(id string, path map[string]bool) int {
		if n, ok := layer[id]; ok {
			return n
		}
		if path[id] {
			return 0 // a loop the scheduler would have refused
		}
		path[id] = true
		n := 0
		for _, dep := range v.taskDeps(v.byTask[id]) {
			n = max(n, depth(dep, path)+1)
		}
		delete(path, id)
		layer[id] = n
		return n
	}
	var out [][]OrchDep
	edges := [][2]string{}
	for _, s := range v.tasks {
		if s.Run != run {
			continue
		}
		n := depth(s.ID, map[string]bool{})
		for len(out) <= n {
			out = append(out, nil)
		}
		out[n] = append(out[n], v.dep(s.ID))
		for _, dep := range v.taskDeps(s) {
			edges = append(edges, [2]string{dep, s.ID})
		}
	}
	return out, edges
}

// depsOf is everything the board shows of the task's dependencies.
func (v *orchView) depsOf(s *orchTaskState) OrchDeps {
	out := OrchDeps{Prereqs: []OrchDep{}, BlockedBy: []OrchDep{}, Dependents: []OrchDep{}}
	for _, id := range v.taskDeps(s) {
		out.Prereqs = append(out.Prereqs, v.dep(id))
	}
	for _, id := range v.blockedBy(s) {
		out.BlockedBy = append(out.BlockedBy, v.dep(id))
	}
	for _, o := range v.tasks {
		if o.Run == s.Run && slices.Contains(o.t.DependsOn, s.ID) {
			out.Dependents = append(out.Dependents, v.dep(o.ID))
		}
	}
	out.Editable = v.depsLocked(s) == nil
	if out.Editable {
		for _, o := range v.tasks {
			if o.Run == s.Run && o.ID != s.ID && !slices.Contains(s.t.DependsOn, o.ID) && o.t.State != sched.Cancelled {
				d := v.dep(o.ID)
				d.Cycle = v.reaches(o.ID, s.ID)
				out.Candidates = append(out.Candidates, d)
			}
		}
		out.AutoStart = len(out.BlockedBy) > 0 && v.status(s) == statusPending && !s.broken()
	}
	out.Graph, out.Edges = v.graph(s.Run)
	return out
}

// addDep has task wait for on as well. The same edge again changes nothing.
func (a *App) addDep(v *orchView, key, task, on string) error {
	s, pre := v.byTask[task], v.byTask[on]
	if s == nil || pre == nil || pre.Run != s.Run {
		missing := task
		if s != nil {
			missing = on
		}
		return refuse("task_not_found", "用 task-list 查看这次运行的任务", "这次运行里没有任务 %s", missing)
	}
	if err := v.depsLocked(s); err != nil {
		return err
	}
	if task == on || v.reaches(on, task) {
		return refuse("dependency_cycle", "用 task-graph 查看依赖图", "%s 已经在等 %s，再加就成环了", pre.Title, s.Title)
	}
	if slices.Contains(s.t.DependsOn, on) {
		return nil
	}
	if _, err := v.db.AddDependency("depend/"+key, task, on); err != nil {
		if errors.Is(err, sched.ErrCycle) {
			return refuse("dependency_cycle", "用 task-graph 查看依赖图", "%s 已经在等 %s，再加就成环了", pre.Title, s.Title)
		}
		return err
	}
	// A worker that waits to start waits for it too. One that a restart put
	// back takes no more edges: dispatchWorkers holds it by its task.
	if last, ok := s.last(); ok && last.t.State == sched.Queued {
		if _, err := v.db.AddDependency("depend/"+key+"/"+last.ID, last.ID, on); err != nil && !errors.Is(err, sched.ErrState) {
			return err
		}
	}
	return nil
}

// removeDep lets task go on without waiting for on.
func (a *App) removeDep(v *orchView, key, task, on string) error {
	s := v.byTask[task]
	if s == nil {
		return refuse("task_not_found", "用 task-list 查看", "没有任务 %s", task)
	}
	if err := v.depsLocked(s); err != nil {
		return err
	}
	if !slices.Contains(v.taskDeps(s), on) {
		return nil
	}
	if _, err := v.db.RemoveDependency("undepend/"+key, task, on); err != nil {
		return err
	}
	if last, ok := s.last(); ok && last.t.State == sched.Queued && slices.Contains(last.t.DependsOn, on) {
		if _, err := v.db.RemoveDependency("undepend/"+key+"/"+last.ID, last.ID, on); err != nil && !errors.Is(err, sched.ErrState) {
			return err
		}
	}
	return nil
}

// autoStart queues a worker for a task that waits: it starts by itself once
// the prerequisites are done. It takes the agent of the last try, else the
// workspace's default.
func (a *App) autoStart(v *orchView, request, task string) error {
	s := v.byTask[task]
	if s == nil {
		return refuse("task_not_found", "用 task-list 查看", "没有任务 %s", task)
	}
	if st := v.status(s); st != statusPending && st != statusReady {
		return refuse("task_not_waiting", "", "任务现在不在等前置")
	}
	in := workerInput{Task: s.ID, Workspace: s.Workspace}
	if in.Workspace == "" {
		if r, ok := v.run(s.Run); ok {
			in.Workspace = r.Workspace
		}
	}
	if last, ok := s.last(); ok {
		job := last.Job
		in.Agent, in.Model, in.Effort, in.Permission, in.KeepOpen = job.Agent, job.Model, job.Effort, job.Permission, job.KeepOpen
		in.Workspace = job.Workspace
		a.again(s, last, &in)
	}
	if in.Workspace == "" {
		return refuse("workspace_required", "", "任务没有所在的项目，用命令行的 worker-start 指明")
	}
	if in.Agent == "" {
		in.Agent = a.defaultAgent("", in.Workspace)
	}
	if in.Agent == "dsh" || in.Agent == "native" {
		in.Agent = indexAgent
	}
	_, err := a.startWorker(v, orchCaller{Address: "user", Workspace: in.Workspace}, request, in)
	return err
}

// depError is the board's reading of a refusal.
func depError(err error) error {
	var c *cmdError
	if !errors.As(err, &c) {
		return err
	}
	switch c.Code {
	case "dependency_cycle":
		return ErrDepCycle
	case "task_settled", "task_dispatched", "run_closed", "task_not_waiting":
		return ErrDepLocked
	case "task_not_found":
		return ErrDepUnknown
	}
	return err
}

// OrchestrationDeps is the task's dependencies, as of the board's last
// refresh.
func (a *App) OrchestrationDeps(task string) (OrchDeps, bool) {
	a.orch.watch.Lock()
	defer a.orch.watch.Unlock()
	for _, r := range a.orch.rows {
		if r.ID == task && r.Deps != nil {
			return *r.Deps, true
		}
	}
	return OrchDeps{}, false
}

// EditOrchestrationDep adds (or, with remove, takes back) a prerequisite of
// a task, as the user. Errors are ErrDepCycle, ErrDepLocked, ErrDepUnknown
// or the scheduler's.
func (a *App) EditOrchestrationDep(task, on string, remove bool) error {
	a.orch.mu.Lock()
	defer a.orch.mu.Unlock()
	defer a.refreshOrchestration()
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	key := strings.Join([]string{task, on, queuedMsgID()}, "/")
	if remove {
		return depError(a.removeDep(v, key, task, on))
	}
	return depError(a.addDep(v, key, task, on))
}

// AutoStartOrchestrationTask queues a worker for the task that starts once
// its prerequisites are done, as the user.
func (a *App) AutoStartOrchestrationTask(task string) error {
	a.orch.mu.Lock()
	defer a.orch.mu.Unlock()
	defer a.refreshOrchestration()
	v, err := a.orchestrated()
	if err != nil {
		return err
	}
	return depError(a.autoStart(v, queuedMsgID(), task))
}

func init() {
	orchWrite("orchestration task-depend", func(q *controlCall, v *orchView, _ orchCaller) (any, error) {
		return q.editDeps(v, false)
	})
	orchWrite("orchestration task-undepend", func(q *controlCall, v *orchView, _ orchCaller) (any, error) {
		return q.editDeps(v, true)
	})
	orchRead("orchestration task-graph", func(_ context.Context, q *controlCall, v *orchView, c orchCaller) (any, error) {
		r, err := v.runOf(c, q.str("run"))
		if err != nil {
			return nil, err
		}
		layers, edges := v.graph(r.ID)
		return map[string]any{"run": r.ID, "layers": layers, "edges": edges, "text": graphText(v, layers)}, nil
	})
}

func (q *controlCall) editDeps(v *orchView, remove bool) (any, error) {
	task := q.str("task")
	on, err := q.list("on")
	if err != nil {
		return nil, err
	}
	if len(on) == 0 {
		return nil, refuse("invalid_argument", "", "--on 至少写一个任务")
	}
	for i, id := range on {
		key := fmt.Sprintf("%s/%d", requestID("dep_", q.Request), i)
		if remove {
			err = q.a.removeDep(v, key, task, id)
		} else {
			err = q.a.addDep(v, key, task, id)
		}
		if err != nil {
			return nil, err
		}
		if v, err = q.a.orchestrated(); err != nil {
			return nil, err
		}
	}
	return map[string]any{"task": v.taskInfo(v.byTask[task], true)}, nil
}

// graphText draws the layers as lines: each task, its state and what it
// waits for.
func graphText(v *orchView, layers [][]OrchDep) string {
	if len(layers) == 0 {
		return "这次运行还没有任务。\n"
	}
	var b strings.Builder
	for i, layer := range layers {
		fmt.Fprintf(&b, "第 %d 层\n", i+1)
		for _, d := range layer {
			fmt.Fprintf(&b, "  %s  %s  [%s]", d.ID, d.Title, d.Status)
			if deps := v.taskDeps(v.byTask[d.ID]); len(deps) > 0 {
				fmt.Fprintf(&b, "  ← %s", strings.Join(deps, ", "))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
