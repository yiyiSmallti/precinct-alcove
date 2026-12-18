package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// What the alcove command and orchestration ask of the window: terminal
// sessions nobody clicked for, and showing a session or a file.

var (
	_ app.TerminalDriver = (*Shell)(nil)
	_ app.WindowDriver   = (*Shell)(nil)
)

func init() { knownPluginNames[app.OrchestrationPlugin] = "编排" }

// local runs fn on this computer's state, also while another device is
// shown, and returns once it ran.
func (s *Shell) local(fn func()) {
	s.now(func() { s.withLocalState(fn) })
}

// localView is the view of one of this computer's workspaces, taken from
// the store when the window has not listed it yet.
func (s *Shell) localView(ws string) *wsView {
	if s.find(ws) == nil && !s.hiddenWS[ws] {
		if w, err := s.App.Workspaces.Find(ws); err == nil {
			s.workspaces = append(s.workspaces, *w)
		}
	}
	return s.view(ws)
}

func (s *Shell) localTerm(ws, id string) *taskView {
	if v := s.views[ws]; v != nil {
		if tk := v.tasks[id]; tk != nil && tk.term != nil {
			return tk
		}
	}
	return nil
}

// StartTerminal implements app.TerminalDriver: the session is listed like
// any other, but the window stays where the user is.
func (s *Shell) StartTerminal(ctx context.Context, start app.TerminalStart) error {
	var ts *termState
	s.local(func() {
		v := s.localView(start.Workspace)
		if v == nil {
			return
		}
		meta := app.NewTerminalTask(start)
		meta.Terminal.View = viewConversation
		if !termsess.Rich(start.Program) {
			meta.Terminal.View = viewTerminal
		}
		tk := s.addTask(v, meta)
		ts = &termState{options: start.Options, conv: termsess.NewConversation(start.Program),
			rec: &termsess.Records{Dir: s.App.TerminalDir(meta.ID)}, patches: map[string]string{}}
		tk.term = ts
		if s.isRemote() {
			// launchTerminal refuses while another device is shown, for
			// what the user starts there; this one is this computer's.
			s.launchLocal(v, tk)
			return
		}
		s.launchTerminal(v, tk, false, false, "")
	})
	if ts == nil {
		return errors.New(tx("找不到工作区"))
	}
	s.App.BroadcastTerminalStateChanged("terminal.created")
	for waits := 0; ; {
		up, why := false, ""
		s.local(func() {
			switch {
			case ts.term != nil:
				up = true
			case ts.launching:
			case ts.missing:
				why = fmt.Sprintf(tx("登录 shell 里找不到 %s"), start.Program)
			case ts.err != "":
				why = ts.err
			case ts.starts > 0:
				up = true // it ran and ended already
			}
		})
		if up {
			// The window saves in the background; whoever asked for the
			// session looks for its record next.
			if _, saved := s.App.Tasks.Get(start.Workspace, start.Session); saved || waits >= 40 {
				return nil
			}
			waits++
		}
		if why != "" {
			s.forgetUnstarted(start.Workspace, start.Session, ts)
			return errors.New(why)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// forgetUnstarted drops a session of StartTerminal's whose program never
// ran, its record too before it returns: whoever asked hears why, and takes
// back the worktree made for it.
func (s *Shell) forgetUnstarted(ws, id string, ts *termState) {
	gone, gen := false, uint64(0)
	s.local(func() {
		if v := s.views[ws]; v != nil {
			if tk := v.tasks[id]; tk != nil && tk.term == ts && ts.starts == 0 {
				gone, gen = true, s.saves.next()
				s.removeTaskView(v, tk)
			}
		}
	})
	if gone {
		key := ws + "\x00" + id
		s.saves.remove([]string{key, key + "\x00meta"}, gen, func() error { return s.App.Tasks.Remove(ws, id) })
		s.App.BroadcastTerminalStateChanged("terminal.closed")
	}
}

// launchLocal is launchTerminal for a new session while another device is
// shown.
func (s *Shell) launchLocal(v *wsView, tk *taskView) {
	ts := tk.term
	ts.launching = true
	ts.gen++
	gen, ws, program := ts.gen, v.ws.ID, tk.meta.Terminal.Program
	go func() {
		why := s.App.TerminalCheck(context.Background(), ws, program)
		missing := why == "" && program != termsess.Shell && termsess.Find(context.Background(), program) == ""
		s.post(func() {
			s.withLocalState(func() {
				if why != "" || missing {
					ts.launching, ts.err, ts.missing = false, why, missing
					return
				}
				s.startProgram(v, tk, gen, false, "")
			})
		})
	}()
}

// TerminalText implements app.TerminalDriver.
func (s *Shell) TerminalText(ws, id string) (text string, ok bool) {
	s.local(func() {
		if tk := s.localTerm(ws, id); tk != nil && tk.term.term != nil {
			text, ok = tk.term.term.Text(), true
		}
	})
	return text, ok
}

// CloseTerminal implements app.TerminalDriver.
func (s *Shell) CloseTerminal(_ context.Context, ws, id string) error {
	s.local(func() {
		if tk := s.localTerm(ws, id); tk != nil {
			if tk.term.term == nil && tk.term.launching {
				tk.term.gen++ // what is starting must not come up
				tk.term.launching, tk.term.err = false, tx("已停止")
				return
			}
			s.hangUp(s.views[ws], tk)
		}
	})
	return nil
}

// pickedModel is the model a task was started with, when it runs on it.
func (s *Shell) pickedModel(tk *taskView) (m catalog.Model, effort string, ok bool) {
	if tk == nil || tk.meta.Model == nil || s.App == nil {
		return m, "", false
	}
	// As App.UsablePick has it, from the list the window holds.
	p := tk.meta.Model
	i := slices.IndexFunc(s.creds, func(c credentials.Credential) bool {
		return c.ID == p.Credential && slices.Contains(credentials.EnabledModels(c), p.Model)
	})
	if i < 0 {
		return m, "", false
	}
	m = s.App.ModelInfo(s.creds[i], p.Model)
	if effort = p.Effort; effort == "" {
		effort = s.runEffort(p.Credential, m)
	}
	return m, effort, true
}

// pickedModelLabel stands where the model chip does for a task that was
// started on a model of its own: the settings' choice does not reach it.
func (s *Shell) pickedModelLabel(c *ui.Context, pal *palette, m catalog.Model, effort string) {
	name := modelTitle(m)
	if len(m.Efforts) > 0 {
		name += fmt.Sprintf(tx(" · 思考 %s"), effortName(effort))
	}
	ui.Text(c, name).FontSize(12).TextColor(pal.subtle).SingleLine().MinWidth(0).Ellipsis("…").Tooltip(tx("这个会话开始时指定了模型，换设置里的模型不影响它。"))
}

// panelTaskForDisplay translates the fixed words of an orchestration panel
// task at display: the app builds its rows in Chinese, as the scheduler's
// queue and cards do.
func panelTaskForDisplay(t app.PanelTask) app.PanelTask {
	if t.Plugin != app.OrchestrationPlugin {
		return t
	}
	if len(t.Actions) > 0 {
		actions := slices.Clone(t.Actions)
		for i := range actions {
			switch actions[i].ID {
			case "close", "stop", "retry", "approve", "reject":
				actions[i].Label = tx(actions[i].Label)
			}
		}
		t.Actions = actions
	}
	if t.Detail != "" {
		t.Detail = orchDetailWords(t.Detail)
	}
	return t
}

// orchDetailWords translates each fixed part of an orchestration task's
// detail; names, models and what a worker said keep their own words.
func orchDetailWords(text string) string {
	if rest, ok := strings.CutPrefix(text, "任务「"); ok {
		if title, tail, ok := strings.Cut(rest, "」要先作决定：\n\n"); ok {
			return fmt.Sprintf(tx("任务「%s」要先作决定：\n\n%s"), title, tail)
		}
	}
	if rest, ok := strings.CutPrefix(text, "编排运行，完成 "); ok {
		if mid, ok := strings.CutSuffix(rest, " 个任务。"); ok {
			if a, b, ok := strings.Cut(mid, " / "); ok {
				if done, e1 := strconv.Atoi(a); e1 == nil {
					if total, e2 := strconv.Atoi(b); e2 == nil {
						return fmt.Sprintf(tx("编排运行，完成 %d / %d 个任务。"), done, total)
					}
				}
			}
		}
	}
	parts := strings.Split(text, "\n\n")
	for i, part := range parts {
		parts[i] = orchDetailPart(part)
	}
	return strings.Join(parts, "\n\n")
}

func orchDetailPart(part string) string {
	switch part {
	case "等待前置任务完成。":
		return tx("等待前置任务完成。")
	case "前置都已完成，等主控派发。":
		return tx("前置都已完成，等主控派发。")
	case "被挡住，等决定。":
		return tx("被挡住，等决定。")
	case "执行者在等你处理，打开它的会话查看。":
		return tx("执行者在等你处理，打开它的会话查看。")
	}
	if rest, ok := strings.CutPrefix(part, "它问主控："); ok {
		return fmt.Sprintf(tx("它问主控：%s"), rest)
	}
	if rest, ok := strings.CutPrefix(part, "进度："); ok {
		return fmt.Sprintf(tx("进度：%s"), rest)
	}
	if rest, ok := strings.CutPrefix(part, "执行者："); ok {
		return orchWorkerWords(rest)
	}
	if why, ok := strings.CutSuffix(part, "。"); ok {
		return fmt.Sprintf(tx("%s。"), reasonText(why))
	}
	return part
}

func orchWorkerWords(rest string) string {
	fields := strings.Split(rest, "，")
	agent, model, effort := fields[0], "", ""
	for _, f := range fields[1:] {
		if v, ok := strings.CutPrefix(f, "模型 "); ok {
			model = v
		} else if v, ok := strings.CutPrefix(f, "推理强度 "); ok {
			effort = v
		}
	}
	switch {
	case model != "" && effort != "":
		return fmt.Sprintf(tx("执行者：%s，模型 %s，推理强度 %s"), agent, model, effort)
	case model != "":
		return fmt.Sprintf(tx("执行者：%s，模型 %s"), agent, model)
	case effort != "":
		return fmt.Sprintf(tx("执行者：%s，推理强度 %s"), agent, effort)
	}
	return fmt.Sprintf(tx("执行者：%s"), agent)
}

// CLIModels are the models an installed agent offers (agent models).
func (s *Shell) CLIModels(ctx context.Context, program string) []app.CLIModel {
	var out []app.CLIModel
	for _, m := range s.readCLIModels(ctx, program) {
		out = append(out, app.CLIModel{ID: m.id, Label: m.label, Efforts: m.efforts})
	}
	return out
}

// TasksListed has the window take up what the alcove command or a worker
// changed in the lists: workspace ws, its new sessions, and those gone.
func (s *Shell) TasksListed(ws string, gone ...string) {
	w, err := s.App.Workspaces.Find(ws)
	var list []tasks.Task
	if err == nil {
		list, _ = s.App.Tasks.List(ws)
	}
	s.post(func() {
		s.withLocalState(func() {
			if err != nil {
				s.dropWorkspace(ws)
				return
			}
			v := s.localView(ws)
			if v == nil {
				return // removed on screen, waiting on its undo
			}
			v.ws = *w
			for i := range s.workspaces {
				if s.workspaces[i].ID == ws {
					s.workspaces[i] = *w
				}
			}
			for _, t := range list {
				if v.tasks[t.ID] == nil && !s.hiddenTasks[ws+"\x00"+t.ID] {
					if !s.indexed(ws, t.ID) {
						s.index[ws] = append(s.index[ws], t)
					}
					s.addTask(v, t)
				}
			}
			for _, id := range gone {
				tk := v.tasks[id]
				if tk == nil {
					continue
				}
				// A save of it still on its way must not bring it back.
				keys, gen := []string{ws + "\x00" + id, ws + "\x00" + id + "\x00meta"}, s.saves.next()
				go s.saves.remove(keys, gen, func() error { return s.App.Tasks.Remove(ws, id) })
				s.removeTaskView(v, tk)
			}
		})
	})
}

// dropWorkspace forgets a workspace that was removed outside the window.
func (s *Shell) dropWorkspace(ws string) {
	if v := s.views[ws]; v != nil {
		s.hangUpWorkspace(v)
	}
	delete(s.views, ws)
	delete(s.index, ws)
	for i := range s.workspaces {
		if s.workspaces[i].ID == ws {
			s.workspaces = append(s.workspaces[:i:i], s.workspaces[i+1:]...)
			break
		}
	}
	if s.isRemote() {
		return // what is shown is another device's
	}
	if s.curWS == ws {
		s.curWS = s.scratchID
	}
	if s.curProj == ws {
		s.curProj = ""
		if ps := s.projects(); len(ps) > 0 {
			s.curProj = ps[0].ID
		}
	}
	if s.page == pageWS+ws {
		s.page = ""
		s.openFirst()
	}
}

// ShowSession implements app.WindowDriver: "" for both only brings the
// window up.
func (s *Shell) ShowSession(ws, id string) error {
	var err error
	s.now(func() {
		if ws == "" {
			return
		}
		if s.isRemote() {
			err = errors.New(tx("窗口正在看另一台设备，先切回本机"))
			return
		}
		v := s.localView(ws)
		switch {
		case v == nil:
			err = errors.New(tx("找不到工作区"))
		case id == "":
			v.current = ""
			s.focus(ws)
		case v.tasks[id] == nil:
			err = errors.New(tx("窗口里没有这个会话"))
		default:
			s.openTask(v, id)
		}
	})
	if err == nil {
		s.raise()
	}
	return err
}

// ShowFile implements app.WindowDriver.
func (s *Shell) ShowFile(ws, path string) error {
	if ws == "" {
		s.openDefault(path)
		return nil
	}
	if err := s.ShowSession(ws, ""); err != nil {
		return err
	}
	s.openFile(ws, path, nil, 0)
	return nil
}

func (s *Shell) raise() {
	if s.Raise != nil && s.Post != nil {
		s.Post(s.Raise)
	}
}

// orchestrationControls are what the user can do with a run or a task of
// orchestration: open the conversation its worker has, and its buttons.
// Those that end something ask once more. A decision's options are drawn
// with every other choice of the user's (panelChoices).
func (s *Shell) orchestrationControls(c *ui.Context, task *app.PanelTask) {
	if task.Plugin != app.OrchestrationPlugin || taskWaitsForChoice(task) {
		return
	}
	var v *wsView
	if task.Session != "" && !s.isRemote() {
		if v = s.view(task.WorkspaceID); v != nil && v.tasks[task.Session] == nil {
			v = nil
		}
	}
	if v == nil && len(task.Actions) == 0 {
		return
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if v != nil && smallButton(c, btnSecondary, tx("打开执行者会话")).Clicked() {
			s.openTask(v, task.Session)
		}
		for _, a := range task.Actions {
			key, label := "orch:"+task.ID+":"+a.ID, tx(a.Label)
			ends := a.Style == "danger"
			if ends && s.danger.waiting(key) {
				label = fmt.Sprintf(tx("确认%s"), label)
			}
			if rowButton(c, a.Style, label, true).Key(key).Clicked() && (!ends || s.danger.press(key)) {
				s.PanelActionClick(task.Plugin, task.ID, a.ID)
			}
		}
	})
}
