package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// Orchestration: any agent coordinates others through the alcove CLI. A run
// holds tasks, which may depend on each other and on decision gates; a
// dispatch is one worker's try at a task. All of it lives in the shared
// scheduler: runs, tasks, gates, notes and mail are Records, a dispatch is
// real work that is claimed, renewed and finished like any other. Nothing
// is stored elsewhere; what a task's state is follows from those.
const (
	orchRunKind  = "alcove.orch.run"
	orchBindKind = "alcove.orch.bind"
	orchTaskKind = "alcove.orch.task"
	orchNoteKind = "alcove.orch.note"
	orchGateKind = "alcove.orch.gate"
	orchKeepKind = "alcove.orch.keep"
	// orchCardsKind marks a run made after orchestration moved its board
	// rows to real cards. A run without it keeps the old rows until it ends.
	orchCardsKind = "alcove.orch.cards"
	workerKind    = "alcove.worker"
)

// A task's status, as the CLI says it.
const (
	statusPending    = "pending" // waits for other tasks
	statusReady      = "ready"
	statusDispatched = "dispatched"
	statusCompleted  = "completed"
	statusFailed     = "failed"
	statusBlocked    = "blocked" // waits for a decision, or was set so
	statusCancelled  = "cancelled"
)

const (
	// maxTries is how many dispatches of a task may be lost in a row
	// before it counts as failed. A worker's own report of failure is an
	// answer, not a loss.
	maxTries = 3
	// maxOrchText bounds one task's spec or mail body.
	maxOrchText = 128 << 10
	maxNote     = 500
)

type orchRun struct {
	ID        string `json:"id"`
	Objective string `json:"objective"`
	Workspace string `json:"workspace,omitempty"`
}

type orchBind struct{ Address, Run string }

type orchTask struct {
	ID        string `json:"id"`
	Run       string `json:"run"`
	Title     string `json:"title"`
	Spec      string `json:"spec,omitempty"`
	Parent    string `json:"parent,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type orchNote struct{ Task, Status, Note, Result, By string }

type orchGate struct {
	ID       string   `json:"id"`
	Run      string   `json:"run"`
	Task     string   `json:"task"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	By       string   `json:"by,omitempty"`
}

// workerJob is a dispatch's payload: all the worker is started with. The
// session is named here, so a restart finds what it already started.
type workerJob struct {
	Run, Task, By, Workspace, Agent string
	Title, Session                  string
	Model, Effort, Permission       string         `json:",omitempty"`
	Depth                           int            // the run's coordinator is 0
	New                             bool           `json:",omitempty"` // in a worktree of its own
	Name, Base                      string         `json:",omitempty"`
	Tree                            *worktree.Info `json:",omitempty"` // the worktree it shares; nil is the workspace folder
	KeepOpen                        bool           `json:",omitempty"`
	RetryOf                         string         `json:",omitempty"`
}

// workerEnd is a finished dispatch's result. Reported: the worker said so
// itself (worker_done).
type workerEnd struct {
	Outcome, Text string
	Reported      bool `json:",omitempty"`
}

type orchState struct {
	mu    sync.Mutex // one command that reads and then writes at a time
	box   Mailbox
	cards sync.Mutex // serializes the one-way sync into the board store

	watch   sync.Mutex // guards the fields below
	workers map[string]*workerWatch
	woke    map[string]bool // mail its reader was already told of
	waiters map[string]int  // addresses a check --wait listens on
	sending map[string]bool // sessions a wake-up is on its way to
	rows    []PanelTask     // the board's, as of the last step
	legacy  map[string]bool // runs made before card markers, shown as old rows
}

// cmdError is a refusal the CLI shows with its code and what to do next.
type cmdError struct{ Code, Message, Next string }

func (e *cmdError) Error() string { return e.Message }

func refuse(code, next, format string, args ...any) error {
	return &cmdError{Code: code, Message: fmt.Sprintf(format, args...), Next: next}
}

// requestID makes the ids of what one command creates: the same request
// sent again names, and so finds, the same things.
func requestID(prefix, request string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + request))
	return prefix + hex.EncodeToString(sum[:6])
}

type orchTaskState struct {
	orchTask
	t      sched.Task
	note   *orchNote // the latest update
	set    string    // the status last set by hand, at sequence noted
	noted  uint64
	result string
	gates  []orchGateState
	tries  []orchDispatch // oldest first
}

type orchGateState struct {
	orchGate
	Answer string `json:"answer,omitempty"`
	AnsBy  string `json:"answeredBy,omitempty"`
	open   bool
	at     time.Time
}

type orchDispatch struct {
	ID  string
	Job workerJob
	t   sched.Task
	end workerEnd
}

func (d orchDispatch) active() bool { return d.t.State == sched.Queued || d.t.State == sched.Running }

// lost reports whether the dispatch ended without the worker saying so and
// without anyone stopping it.
func (d orchDispatch) lost() bool { return d.t.State == sched.Failed && !d.end.Reported }

type orchRunState struct {
	orchRun
	t sched.Task
}

// orchView is one reading of everything orchestration has in the
// scheduler.
type orchView struct {
	db         *sched.Scheduler
	runs       []orchRunState
	tasks      []*orchTaskState
	byTask     map[string]*orchTaskState
	dispatches []orchDispatch
	bound      map[string]string // address -> run
	leader     map[string]string // run -> address
	kept       map[string]bool
	carded     map[string]bool // runs made with real board cards
	keepAll    bool            // the user has finished workers stay open
}

func read[T any](t sched.Task) (v T) {
	_ = json.Unmarshal([]byte(t.Payload), &v)
	return v
}

func dispatchOf(t sched.Task) orchDispatch {
	d := orchDispatch{ID: t.ID, Job: read[workerJob](t), t: t}
	if n := len(t.Runs); n > 0 && t.State != sched.Queued && t.State != sched.Running {
		if json.Unmarshal([]byte(t.Runs[n-1].Result), &d.end) != nil {
			d.end.Text = t.Runs[n-1].Result
		}
	}
	return d
}

func (a *App) orchestrated() (*orchView, error) {
	db, err := a.Scheduler()
	if err != nil {
		return nil, err
	}
	v := &orchView{db: db, byTask: map[string]*orchTaskState{}, bound: map[string]string{}, leader: map[string]string{}, kept: map[string]bool{}, carded: map[string]bool{}}
	for _, t := range db.List(orchRunKind) {
		v.runs = append(v.runs, orchRunState{read[orchRun](t), t})
	}
	if len(v.runs) == 0 {
		return v, nil
	}
	for _, t := range db.List(orchCardsKind) {
		if t.State == sched.Queued && t.Payload == "true" {
			v.carded[t.Session] = true
		}
	}
	v.keepAll = a.orchLimits().KeepWorkers
	for _, t := range db.List(orchBindKind) {
		if b := read[orchBind](t); t.State == sched.Queued {
			v.bound[b.Address], v.leader[b.Run] = b.Run, b.Address
		}
	}
	for _, t := range db.List(orchTaskKind) {
		s := &orchTaskState{orchTask: read[orchTask](t), t: t}
		if len(t.Runs) > 0 {
			s.result = t.Runs[0].Result
		}
		v.tasks = append(v.tasks, s)
		v.byTask[s.ID] = s
	}
	for _, t := range db.List(orchNoteKind) {
		n := read[orchNote](t)
		if s := v.byTask[n.Task]; s != nil {
			s.note = &n
			if n.Status != "" {
				s.set, s.noted = n.Status, t.Sequence
			}
		}
	}
	for _, t := range db.List(orchGateKind) {
		g := orchGateState{orchGate: read[orchGate](t), open: t.State == sched.Queued, at: t.Created}
		if len(t.Runs) > 0 {
			g.Answer, g.AnsBy = t.Runs[0].Result, t.Runs[0].Worker
		}
		if s := v.byTask[g.Task]; s != nil {
			s.gates = append(s.gates, g)
		}
	}
	for _, t := range db.List(workerKind) {
		d := dispatchOf(t)
		v.dispatches = append(v.dispatches, d)
		if s := v.byTask[d.Job.Task]; s != nil {
			s.tries = append(s.tries, d)
		}
	}
	for _, t := range db.List(orchKeepKind) {
		v.kept[t.Session] = t.Payload == "keep"
	}
	return v, nil
}

func (v *orchView) run(id string) (orchRunState, bool) {
	i := slices.IndexFunc(v.runs, func(r orchRunState) bool { return r.ID == id })
	if i < 0 {
		return orchRunState{}, false
	}
	return v.runs[i], true
}

func (v *orchView) dispatch(id string) (orchDispatch, bool) {
	id = strings.TrimPrefix(id, "dispatch:")
	i := slices.IndexFunc(v.dispatches, func(d orchDispatch) bool { return d.ID == id })
	if i < 0 {
		return orchDispatch{}, false
	}
	return v.dispatches[i], true
}

// over is when the dispatch was cut off: stopped, lost, or its run closed.
// Nothing sent before that may set its worker to work again. ok is false
// for one that still has work, or ended with a report of its own.
func (v *orchView) over(d orchDispatch) (at time.Time, ok bool) {
	if r, found := v.run(d.Job.Run); found && r.t.State != sched.Queued {
		at, ok = r.t.Updated, true
	}
	if !d.active() && !d.end.Reported {
		at, ok = maxTime(at, d.t.Updated), true
	}
	return at, ok
}

// of is the latest dispatch whose worker is the session.
func (v *orchView) of(session string) (orchDispatch, bool) {
	for _, d := range slices.Backward(v.dispatches) {
		if d.Job.Session == session {
			return d, true
		}
	}
	return orchDispatch{}, false
}

func (s *orchTaskState) last() (orchDispatch, bool) {
	if len(s.tries) == 0 {
		return orchDispatch{}, false
	}
	return s.tries[len(s.tries)-1], true
}

func (s *orchTaskState) openGates() (out []orchGateState) {
	for _, g := range s.gates {
		if g.open {
			out = append(out, g)
		}
	}
	return out
}

// broken reports whether the last maxTries dispatches were all lost since
// the task was last set by hand.
func (s *orchTaskState) broken() bool {
	n := 0
	for _, d := range slices.Backward(s.tries) {
		if d.t.Sequence < s.noted || !d.lost() {
			break
		}
		n++
	}
	return n >= maxTries
}

func (v *orchView) status(s *orchTaskState) string {
	switch s.t.State {
	case sched.Succeeded:
		return statusCompleted
	case sched.Cancelled, sched.Failed:
		return statusCancelled
	}
	last, tried := s.last()
	if tried && last.active() {
		return statusDispatched
	}
	if len(s.openGates()) > 0 {
		return statusBlocked
	}
	set := s.set != "" && (!tried || s.noted > last.t.Sequence)
	if set && (s.set == statusBlocked || s.set == statusFailed) {
		return s.set
	}
	if !set && tried && (last.t.State == sched.Failed && last.end.Reported || s.broken()) {
		return statusFailed
	}
	for _, id := range s.t.DependsOn {
		if dep, ok := v.db.Get(id); ok && dep.State != sched.Succeeded {
			return statusPending
		}
	}
	return statusReady
}

// record submits one Record of kind; the same id and value again is the
// same record.
func record(db *sched.Scheduler, kind, id, session string, value any, deps ...string) (sched.Task, error) {
	payload, ok := value.(string)
	if !ok {
		b, err := json.Marshal(value)
		if err != nil {
			return sched.Task{}, err
		}
		payload = string(b)
	}
	return db.Submit("new/"+id, sched.Spec{ID: id, Kind: kind, Session: session, Payload: payload, DependsOn: deps, Record: true})
}

// orchCaller is who runs a command.
type orchCaller struct {
	Address   string `json:"address"`
	Session   string `json:"session,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	// Dispatch is the one the caller works on, "" for a coordinator.
	Dispatch string `json:"dispatch,omitempty"`
	Folder   string `json:"folder,omitempty"`
}

// addresses are all the caller gets mail at.
func (v *orchView) addresses(c orchCaller) []string {
	out := []string{c.Address}
	if c.Session != "" {
		out = append(out, "session:"+c.Session)
		for _, d := range v.dispatches {
			if d.Job.Session == c.Session {
				out = append(out, "dispatch:"+d.ID)
			}
		}
	}
	for run, who := range v.leader {
		if slices.Contains(out, who) {
			out = append(out, "run:"+run)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// runOf is the run a command means: the one named, the one the caller works
// in, or the one it is bound to.
func (v *orchView) runOf(c orchCaller, named string) (orchRunState, error) {
	if named == "" {
		if d, ok := v.dispatch(c.Dispatch); ok {
			named = d.Job.Run
		} else {
			named = v.bound[c.Address]
		}
	}
	if named == "" {
		return orchRunState{}, refuse("run_required", "先用 run-create 建一次运行，或用 --run 指明", "这里还没有绑定编排运行")
	}
	r, ok := v.run(named)
	if !ok {
		return r, refuse("run_not_found", "用 run-list 查看", "没有编排运行 %s", named)
	}
	return r, nil
}

func checkText(what, text string) error {
	if strings.TrimSpace(text) == "" {
		return refuse("invalid_argument", "", "%s不能为空", what)
	}
	if len(text) > maxOrchText {
		return refuse("invalid_argument", "把长内容写进文件，在任务里写明路径", "%s太长，最多 %d KB", what, maxOrchText>>10)
	}
	return nil
}

func (a *App) createRun(v *orchView, c orchCaller, request, objective string) (orchRun, error) {
	if err := checkText("运行目标", objective); err != nil {
		return orchRun{}, err
	}
	r := orchRun{ID: requestID("run_", request), Objective: objective, Workspace: c.Workspace}
	if _, err := record(v.db, orchRunKind, r.ID, r.ID, r); err != nil {
		return r, err
	}
	if _, err := record(v.db, orchCardsKind, "orchcards_"+r.ID, r.ID, true); err != nil {
		return r, err
	}
	return r, a.bindRun(v, c, request, r.ID)
}

// bindRun makes the caller the run's coordinator: its mail wakes them from
// now on.
func (a *App) bindRun(v *orchView, c orchCaller, request, run string) error {
	id := requestID("bind_", request)
	if _, err := record(v.db, orchBindKind, id, c.Address, orchBind{c.Address, run}); err != nil {
		return err
	}
	for _, t := range v.db.List(orchBindKind) {
		if t.State == sched.Queued && t.Session == c.Address && t.ID != id {
			if _, err := v.db.Settle("rebound/"+t.ID, t.ID, c.Address, sched.Stopped, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

type taskInput struct {
	Title, Spec, Parent string
	Deps                []string
}

func (a *App) createTask(v *orchView, c orchCaller, request, run string, in taskInput) (orchTask, error) {
	if err := checkText("任务说明", in.Spec); err != nil {
		return orchTask{}, err
	}
	if r, ok := v.run(run); !ok || r.t.State != sched.Queued {
		return orchTask{}, refuse("run_closed", "用 run-create 新建", "运行 %s 已经结束", run)
	}
	for _, id := range append(slices.Clone(in.Deps), in.Parent) {
		if dep := v.byTask[id]; id != "" && (dep == nil || dep.Run != run) {
			return orchTask{}, refuse("task_not_found", "用 task-list 查看这次运行的任务", "这次运行里没有任务 %s", id)
		}
	}
	if in.Title == "" {
		in.Title = truncateTitle(in.Spec)
	}
	t := orchTask{ID: requestID("task_", request), Run: run, Title: in.Title, Spec: in.Spec, Parent: in.Parent, Workspace: c.Workspace}
	_, err := record(v.db, orchTaskKind, t.ID, run, t, in.Deps...)
	return t, err
}

type taskUpdate struct{ Status, Note, Result string }

// updateTask records what a person or agent says about the task; completing
// it lets the tasks that depend on it go on.
func (a *App) updateTask(v *orchView, c orchCaller, request, id string, u taskUpdate) error {
	s := v.byTask[id]
	if s == nil {
		return refuse("task_not_found", "用 task-list 查看", "没有任务 %s", id)
	}
	if u.Status == "" && u.Note == "" && u.Result == "" {
		return refuse("invalid_argument", "", "要改什么：--status、--note 或 --result")
	}
	if len([]rune(u.Note)) > maxNote {
		return refuse("invalid_argument", "", "--note 最多 %d 字", maxNote)
	}
	switch u.Status {
	case "", statusPending, statusReady, statusBlocked, statusFailed, statusCompleted:
	default:
		return refuse("invalid_argument", "", "--status 只能是 pending、ready、blocked、failed 或 completed")
	}
	// A worker's progress is its own task's only.
	if c.Dispatch != "" && u.Status != "" {
		if d, ok := v.dispatch(c.Dispatch); ok && d.Job.Task == id {
			return refuse("worker_must_report", "用 send --type worker_done 汇报结果", "执行者不能直接改自己任务的状态")
		}
	}
	// A dispatch that still runs keeps its task: only its report, or
	// stopping it, changes the task's state.
	if last, ok := s.last(); u.Status != "" && ok && last.active() {
		return refuse("task_dispatched", "先等它汇报，或 worker-stop --dispatch "+last.ID, "执行者 %s 还在做这个任务", last.ID)
	}
	if s.t.State != sched.Queued {
		if u.Status == statusCompleted && s.t.State == sched.Succeeded {
			return nil
		}
		if u.Status != "" {
			return refuse("task_settled", "要重做就新建一个任务", "任务已经结束，状态不能再改")
		}
	}
	if u.Status == statusCompleted {
		return a.completeTask(v.db, id, c.Address, u.Result)
	}
	if u.Result != "" && u.Note == "" {
		u.Note = u.Result
	}
	_, err := record(v.db, orchNoteKind, requestID("note_", request), id, orchNote{Task: id, Status: u.Status, Note: u.Note, Result: u.Result, By: c.Address})
	return err
}

func (a *App) completeTask(db *sched.Scheduler, id, by, result string) error {
	_, err := db.Settle("complete/"+id, id, by, sched.Success, result)
	switch {
	case errors.Is(err, sched.ErrNotReady):
		return refuse("task_blocked", "先完成它的前置任务并答复决策门", "任务还有没完成的前置，不能算完成")
	case errors.Is(err, sched.ErrState), errors.Is(err, sched.ErrConflict):
		return nil // settled before
	}
	return err
}

func (a *App) createGate(v *orchView, c orchCaller, request, task, question string, options []string) (orchGate, error) {
	s := v.byTask[task]
	if s == nil {
		return orchGate{}, refuse("task_not_found", "用 task-list 查看", "没有任务 %s", task)
	}
	if err := checkText("问题", question); err != nil {
		return orchGate{}, err
	}
	if s.t.State != sched.Queued {
		return orchGate{}, refuse("task_settled", "", "任务已经结束，不用再决定")
	}
	g := orchGate{ID: requestID("gate_", request), Run: s.Run, Task: task, Question: question, Options: options, By: c.Address}
	if slices.ContainsFunc(s.gates, func(old orchGateState) bool { return old.ID == g.ID }) && slices.Contains(s.t.DependsOn, g.ID) {
		return g, nil // the same request again
	}
	last, tried := s.last()
	if tried && last.t.State == sched.Running {
		return g, refuse("task_dispatched", "等它汇报后再设；要马上停就先 worker-stop --dispatch "+last.ID+"。执行者自己要主控决定时用 ask",
			"执行者 %s 已经在做这个任务，决策门拦不住它", last.ID)
	}
	if _, err := record(v.db, orchGateKind, g.ID, s.Run, g); err != nil {
		return g, err
	}
	if _, err := v.db.AddDependency("gate/"+g.ID, task, g.ID); err != nil {
		return g, err
	}
	// A dispatch that waits already has prerequisites of its own. One that
	// Alcove's restart put back in the queue takes no more: dispatchWorkers
	// holds it.
	if tried && last.t.State == sched.Queued {
		if _, err := v.db.AddDependency("gate/"+g.ID+"/"+last.ID, last.ID, g.ID); err != nil && !errors.Is(err, sched.ErrState) {
			return g, err
		}
	}
	return g, nil
}

// answerGate settles a gate and tells the coordinator, unless that is who
// answered.
func (a *App) answerGate(v *orchView, id, by, answer string) (orchGate, error) {
	t, ok := v.db.Get(id)
	if !ok || t.Kind != orchGateKind {
		return orchGate{}, refuse("gate_not_found", "用 gate-list 查看", "没有决策门 %s", id)
	}
	g := read[orchGate](t)
	if err := checkText("答复", answer); err != nil {
		return g, err
	}
	if len(g.Options) > 0 && !slices.Contains(g.Options, answer) {
		return g, refuse("invalid_argument", "可选："+strings.Join(g.Options, "、"), "答复不在选项里")
	}
	if _, err := v.db.Settle("answer/"+id, id, by, sched.Success, answer); err != nil {
		if errors.Is(err, sched.ErrState) || errors.Is(err, sched.ErrConflict) {
			return g, refuse("gate_resolved", "", "这个决策门已经有答复了")
		}
		return g, err
	}
	if v.leader[g.Run] == by {
		return g, nil
	}
	_, err := a.mailbox().Send(Mail{ID: "answer_" + id, Run: g.Run, From: by, To: "run:" + g.Run, Type: mailQuestion, Task: g.Task,
		Subject: "决策门已答复：" + oneLineClip(g.Question, 80), Body: answer, Thread: id, ReplyTo: id})
	return g, err
}

func oneLineClip(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

type workerInput struct {
	Task, Agent, Model, Effort, Permission string
	Worktree, Name, Base, Workspace        string
	RetryOf                                string
	KeepOpen                               bool
	tree                                   *worktree.Info
}

// startWorker queues one dispatch of the task. The dispatcher starts it as
// soon as its prerequisites and the limits allow.
func (a *App) startWorker(v *orchView, c orchCaller, request string, in workerInput) (orchDispatch, error) {
	id := requestID("disp_", request)
	if t, ok := v.db.Get(id); ok {
		return dispatchOf(t), nil // the same request again
	}
	s := v.byTask[in.Task]
	if s == nil {
		return orchDispatch{}, refuse("task_not_found", "用 task-list 查看", "没有任务 %s", in.Task)
	}
	switch st := v.status(s); st {
	case statusDispatched:
		last, _ := s.last()
		return orchDispatch{}, refuse("task_dispatched", "用 worker-show --dispatch "+last.ID+" 查看", "执行者 %s 已经在做这个任务", last.ID)
	case statusCompleted, statusCancelled:
		return orchDispatch{}, refuse("task_settled", "要重做就新建一个任务", "任务已经结束")
	}
	if s.broken() {
		return orchDispatch{}, refuse("circuit_broken", "查明原因后用 task-update --status ready 再派", "这个任务连着 %d 次中途断掉，不再自动派", maxTries)
	}
	if in.RetryOf != "" {
		if d, ok := v.dispatch(in.RetryOf); !ok || d.Job.Task != in.Task || d.active() {
			return orchDispatch{}, refuse("invalid_argument", "", "--retry-of 要写这个任务里已经结束的一次派发")
		}
	}
	depth, parent := 1, ""
	if d, ok := v.dispatch(c.Dispatch); ok {
		depth, parent = d.Job.Depth+1, d.ID
	}
	if limit := a.orchLimits().Depth; depth > limit {
		return orchDispatch{}, refuse("nested_worker_depth_exceeded", "在这里自己做完这部分，或汇报给上级", "执行者嵌套最多 %d 层", limit)
	}
	prefix := "term-"
	if in.Agent == indexAgent {
		prefix = "chat-"
	}
	job := workerJob{Run: s.Run, Task: s.ID, By: c.Address, Workspace: in.Workspace, Agent: in.Agent, Title: s.Title,
		Session: requestID(prefix, request), Model: in.Model, Effort: in.Effort, Permission: in.Permission, Depth: depth,
		New: in.Worktree == worktreeNew, Name: in.Name, Base: in.Base, Tree: in.tree, KeepOpen: in.KeepOpen, RetryOf: in.RetryOf}
	if parent == "" {
		job.By = "run:" + s.Run
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return orchDispatch{}, err
	}
	t, err := v.db.Submit("new/"+id, sched.Spec{ID: id, Kind: workerKind, Payload: string(payload), Session: job.Session, Device: a.Identity.ID,
		Workspace: in.Workspace, Executor: in.Agent, Parent: parent, DependsOn: s.t.DependsOn, Timeout: v.db.Limits().Timeout})
	if err != nil {
		return orchDispatch{}, err
	}
	return dispatchOf(t), nil
}

// again places a worker that takes over from old where old was: in the
// worktree it had, else in one of its own when that is what it was to get.
func (a *App) again(s *orchTaskState, old orchDispatch, in *workerInput) {
	job := old.Job
	in.RetryOf = old.ID
	if in.Workspace == job.Workspace {
		if in.tree = a.workerTree(job); in.tree != nil {
			in.KeepOpen = in.KeepOpen || job.New
			return
		}
	}
	if !job.New {
		return
	}
	in.Worktree = worktreeNew
	if in.Base == "" {
		in.Base = job.Base
	}
	if in.Name == "" && job.Name != "" {
		in.Name = job.Name
		if old.t.State == sched.Failed {
			// The branch it asked for may be what it failed on.
			if job.RetryOf != "" {
				in.Name = strings.TrimSuffix(in.Name, fmt.Sprintf("-%d", len(s.tries)))
			}
			in.Name += fmt.Sprintf("-%d", len(s.tries)+1)
		}
	}
}

// orchLimits are the user's limits on workers (设置 › 通用 › 命令行与编排).
func (a *App) orchLimits() Orchestration {
	st, _ := a.Settings()
	return st.Orchestration.norm()
}

// Orchestration is the limits in force.
func (a *App) Orchestration() Orchestration { return a.orchLimits() }

// SetOrchestration saves them.
func (a *App) SetOrchestration(o Orchestration) error {
	st, err := a.Settings()
	if err != nil {
		return err
	}
	st.Orchestration = o
	return a.SaveSettings(st)
}

// Orchestration are the user's limits on agents that start agents.
type Orchestration struct {
	// Depth is how deep workers may start workers: the coordinator's own
	// are 1. Workers is how many may work at once. Zero is the default.
	Depth   int `json:"depth,omitempty"`
	Workers int `json:"workers,omitempty"`
	// KeepWorkers leaves finished workers' terminals open.
	KeepWorkers bool `json:"keepWorkers,omitempty"`
	// Approve lets a coordinator allow what its workers ask the user to
	// approve, one request at a time.
	Approve bool `json:"approve,omitempty"`
}

func (o Orchestration) norm() Orchestration {
	if o.Depth <= 0 {
		o.Depth = 4
	}
	if o.Workers <= 0 {
		o.Workers = 8
	}
	return o
}

// closeRun ends a run for good: what still runs is stopped, what waits is
// dropped, nothing on disk is deleted.
func (a *App) closeRun(v *orchView, run, by string) error {
	for _, d := range v.dispatches {
		if d.Job.Run == run && d.active() {
			if err := a.stopWorker(v, d, "编排运行已结束"); err != nil {
				return err
			}
		}
	}
	for _, kind := range []string{orchTaskKind, orchGateKind, orchBindKind} {
		for _, t := range v.db.List(kind) {
			if t.State != sched.Queued || kind != orchBindKind && t.Session != run || kind == orchBindKind && read[orchBind](t).Run != run {
				continue
			}
			if _, err := v.db.Cancel("close/"+t.ID, t.ID); err != nil && !errors.Is(err, sched.ErrState) {
				return err
			}
		}
	}
	_, err := v.db.Settle("close/"+run, run, by, sched.Success, "")
	if errors.Is(err, sched.ErrState) || errors.Is(err, sched.ErrConflict) {
		return nil
	}
	return err
}
