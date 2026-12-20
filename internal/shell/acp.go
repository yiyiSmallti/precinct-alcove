package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/acp"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The saved view pins the transport independently of later preferences.
// The terminal task already owns the workspace checks, worktree and ledger.
const viewACP = "acp"

func (t *taskView) isACP() bool { return t.isTerminal() && t.meta.Terminal.View == viewACP }
func (ts *termState) alive() bool {
	return ts != nil && (ts.term != nil || ts.acp != nil && ts.acp.client != nil)
}

type acpState struct {
	pushing   bool // an update for other devices is on its way (acpPushSoon)
	first     string
	client    *acp.Client
	session   acp.Session
	cancel    context.CancelFunc
	asks      []*acpAsk
	switching bool
	plan      *events.Entry
	tools     map[string]*events.Entry
}

func (s *Shell) initialAgentView(program string) string {
	a, ok := agents.Get(program)
	if !ok {
		return viewTerminal
	}
	pref, _ := s.App.AgentSettings().Read(program)
	pref = s.agentPref(pref)
	if pref.Surface == "terminal" {
		return viewTerminal
	}
	if usesACP(a, pref) {
		return viewACP
	}
	if termsess.Rich(program) {
		return viewConversation
	}
	return viewTerminal
}

func (s *Shell) openACP(v *wsView, tk *taskView, inv agents.Invocation, first string) {
	ts, m := tk.term, tk.meta.Terminal
	ts.dir = terminalDir(v, tk)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	a := &acpState{cancel: cancel, first: first}
	ts.acp, ts.launching = a, true
	cfg := acp.Config{Command: inv.Command, Args: inv.Args, Env: inv.Env, AuthMethods: inv.AuthMethods, AskMode: inv.AskMode, AskConfig: inv.AskConfig, Dir: ts.dir, Resume: m.AgentSession}
	post := func(f func()) {
		s.post(func() {
			s.withLocalState(func() {
				if ts.acp == a {
					f()
				}
			})
		})
	}
	cfg.Update = func(u acp.Update) { post(func() { a.apply(tk, u); s.acpPushSoon(v, tk, a) }) }
	cfg.Permission = func(ctx context.Context, req acp.Permission) string {
		ask := &acpAsk{req: req, ctx: ctx, answer: make(chan string, 1)}
		post(func() {
			if ctx.Err() == nil {
				s.acpAsked(v, tk, a, ask)
			}
		})
		select {
		case <-ctx.Done():
			return ""
		case id := <-ask.answer:
			return id
		}
	}
	s.notifyTerminalRemote(v, tk, false) // connecting
	s.followers.Add(1)
	go func() {
		defer s.followers.Done()
		client, session, err := acp.Start(ctx, cfg)
		cancel()
		s.post(func() {
			s.withLocalState(func() {
				if ts.acp != a || s.quitting.Load() || s.views[v.ws.ID] != v || v.tasks[tk.meta.ID] != tk {
					if client != nil {
						go client.Close()
					}
					return
				}
				a.cancel = nil
				ts.launching = false
				if err != nil {
					ts.acp = nil
					s.releaseHold(v, tk)
					ts.err = describe(err)
					m.Exited = true
					if first != "" && tk.input == "" {
						setDraft(&tk.input, first)
					}
					s.saveTask(v, tk)
					s.acpPush(v, tk)
					return
				}
				a.first = ""
				a.client, a.session = client, session
				ts.run, ts.exited, ts.started, ts.sessionStarted, ts.byAlcove = ts.gen, client.Done, time.Now(), true, false
				if m.Exited && s.exportsTerminal(v, tk) {
					m.RepoSession = uuid4()
				}
				m.AgentSession, m.Exited, m.EndedAt, m.ExitCode = session.SessionID, false, time.Time{}, 0
				// load replays history before returning. Replace the cached transcript
				// only if there is actual message history, never append it a second time.
				for _, u := range session.History {
					if u.SessionUpdate == "user_message_chunk" && u.Text() != "" {
						ts.conv.Entries = nil
						for _, item := range session.History {
							a.apply(tk, item)
						}
						a.finish(tk)
						break
					}
				}
				a.session.History = nil
				ts.ledgerReady, ts.ledgerFrom = true, len(ts.conv.Entries)
				s.saveTask(v, tk)
				s.saveTerminalManifest(v, tk)
				s.exportTerminalStart(v, tk)
				s.saveTerminalConversation(tk)
				s.acpPush(v, tk)
				if first != "" {
					paths := composerAttach[&tk.input]
					delete(composerAttach, &tk.input)
					s.sendACP(v, tk, first, paths)
				}
				go func() { <-client.Done(); post(func() { s.closeACP(v, tk, false) }) }()
			})
		})
	}()
}

func (a *acpState) finish(tk *taskView) {
	for _, e := range tk.term.conv.Entries {
		if e.Streaming {
			e.Streaming = false
		}
		if e.Kind == events.Tool && !e.Done {
			e.Done = true
			if e.Result == "" {
				e.Result = "步骤已结束，未收到结果"
			}
		}
	}
	a.dropAsks()
	a.tools, a.plan = nil, nil
	tk.session.Status = "idle"
}

func (s *Shell) closeACP(v *wsView, tk *taskView, byUser bool) {
	ts, m := tk.term, tk.meta.Terminal
	a := ts.acp
	if a == nil {
		return
	}
	ts.acp, ts.launching, ts.sessionStarted, ts.byAlcove = nil, false, false, byUser
	if a.first != "" && tk.input == "" {
		setDraft(&tk.input, a.first)
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.client != nil {
		ts.followDone = make(chan struct{})
		s.followers.Add(1)
		go func(done chan struct{}) {
			defer s.followers.Done()
			defer close(done)
			a.client.Close()
			<-a.client.Done()
		}(ts.followDone)
	}
	if !byUser {
		ts.err = tx("Agent 已断开连接，可点「继续」尝试恢复。")
	}
	a.finish(tk)
	m.Exited, m.EndedAt = true, time.Now().UTC()
	tk.meta.UpdatedAt = m.EndedAt
	s.saveTask(v, tk)
	s.saveTerminalConversation(tk)
	s.saveTerminalManifest(v, tk)
	if a.client != nil {
		s.exportTerminalEnd(v, tk)
	}
	s.acpPush(v, tk)
	if s.App != nil {
		s.App.BroadcastTerminalStateChanged("terminal.exited")
	}
}

func (a *acpState) add(tk *taskView, kind events.Kind, text string) *events.Entry {
	e := &events.Entry{Key: "acp-" + newID(), Kind: kind, Text: text}
	ts := tk.term
	ts.conv.Entries = append(ts.conv.Entries, e)
	tk.session.Entries = ts.conv.Entries
	return e
}
func (a *acpState) apply(tk *taskView, u acp.Update) {
	ts := tk.term
	ts.convSeq++
	a.session.Options.Apply(u)
	switch u.SessionUpdate {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk":
		text := u.Text()
		if text == "" {
			return
		}
		kind := events.Assistant
		if u.SessionUpdate == "user_message_chunk" {
			kind = events.User
		} else if u.SessionUpdate == "agent_thought_chunk" {
			kind = events.Reasoning
		}
		if list := ts.conv.Entries; len(list) > 0 {
			last := list[len(list)-1]
			if last.Kind == kind && last.Streaming {
				last.Text += text
				return
			}
		}
		a.add(tk, kind, text).Streaming = true
	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		if a.tools == nil {
			a.tools = map[string]*events.Entry{}
		}
		e := a.tools[u.ToolCallID]
		if e == nil {
			e = a.add(tk, events.Tool, "")
			e.CallID, e.ToolName = u.ToolCallID, "工具"
			a.tools[u.ToolCallID] = e
		}
		if u.Title != "" {
			e.ToolName = u.Title
		}
		if len(u.RawInput) > 0 {
			e.Args = string(u.RawInput)
		}
		if text := u.Text(); text != "" {
			e.Result = text
			e.Output = text
		}
		if u.Status != "" {
			e.Done = u.Status == "completed" || u.Status == "failed" || u.Status == "cancelled"
			e.IsError = u.Status == "failed"
		}
	case "plan":
		if a.plan == nil {
			a.plan = a.add(tk, events.Assistant, "")
		}
		var b strings.Builder
		b.WriteString("**计划**\n")
		for _, step := range u.Entries {
			status := "待办"
			switch step.Status {
			case "completed":
				status = "已完成"
			case "in_progress":
				status = "进行中"
			}
			fmt.Fprintf(&b, "\n- %s · %s", status, step.Content)
		}
		a.plan.Text = b.String()
	}
}

func (s *Shell) sendACP(v *wsView, tk *taskView, text string, paths []string) {
	ts := tk.term
	a := ts.acp
	if a == nil || a.client == nil || a.switching || tk.session.Running() || tk.meta.HandedTo != "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	ts.err = ""
	tk.session.Status = "running"
	caps := a.session.Prompt
	go func() {
		blocks, err := caps.Blocks(text, paths)
		s.post(func() {
			s.withLocalState(func() {
				if ts.acp != a {
					return
				}
				if err != nil || ctx.Err() != nil {
					cancel()
					a.cancel = nil
					tk.session.Status = "idle"
					if err != nil {
						ts.err = describe(err)
					}
					if tk.input == "" {
						setDraft(&tk.input, text)
					}
					composerAttach[&tk.input] = append(paths, composerAttach[&tk.input]...)
					s.acpPush(v, tk)
					return
				}
				for _, p := range paths {
					s.releaseImage(p)
				}
				shown := text
				for _, p := range paths {
					shown += "\n附件 · " + filepath.Base(p)
				}
				a.add(tk, events.User, shown)
				if len(ts.conv.Entries) == 1 && tk.meta.HandedFrom == "" {
					tk.meta.Title = titleFrom(shown)
				}
				tk.meta.UpdatedAt = time.Now().UTC()
				s.saveTask(v, tk)
				s.saveTerminalConversation(tk)
				s.exportTerminalRunning(v, tk)
				s.acpPush(v, tk)
				go func() {
					reason, err := a.client.Prompt(ctx, blocks)
					cancel()
					s.post(func() {
						s.withLocalState(func() {
							if ts.acp != a {
								return
							}
							a.cancel = nil
							a.finish(tk)
							switch {
							case errors.Is(err, context.Canceled) || reason == "cancelled":
								a.add(tk, events.Notice, "已停止")
							case err != nil:
								ts.err = describe(err)
								a.add(tk, events.Notice, ts.err).IsError = true
								s.notifyTaskAlert(mesh.TaskAlert{Session: tk.meta.ID, Kind: mesh.AlertFailed, Message: "任务执行失败，打开任务查看原因"})
								s.noteTerminalTurn(tk)
							default:
								if reason != "" && reason != "end_turn" {
									a.add(tk, events.Notice, "本轮结束 · "+reason)
								}
								s.notifyTerminalTurn(tk, false)
							}
							tk.meta.UpdatedAt = time.Now().UTC()
							s.saveTask(v, tk)
							s.saveTerminalConversation(tk)
							s.exportTerminal(v, tk)
							s.staleFiles(ts.dir)
							s.acpPush(v, tk)
						})
					})
				}()
			})
		})
	}()
}

func usesACP(a agents.Agent, p agents.Preferences) bool {
	_, supported := a.ACP()
	return supported && p.Surface != "terminal" && (p.Surface == "chat" || !termsess.Rich(a.ID))
}

// Transfer the actual selection, never infer attachment paths from text.
func (s *Shell) sendFirstACPFiles(v *wsView, input *string, text string) bool {
	if len(composerAttach[input]) == 0 || s.isRemote() || s.startErr != "" {
		return false
	}
	program, ok := strings.CutPrefix(v.draftRuntime, draftTerminal)
	if !ok || s.initialAgentView(program) != viewACP {
		return false
	}
	if text == "" {
		text = "请看附件。"
	}
	v.err = ""
	tk := s.newTerminal(v, program, s.newTaskWorktree(v), text)
	if tk != nil {
		composerAttach[&tk.input] = composerAttach[input]
		delete(composerAttach, input)
	}
	return true
}
