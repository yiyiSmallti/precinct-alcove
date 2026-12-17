package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/chatcheckpoint"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type chatAction struct {
	plan                                      *app.ChatBranch
	files                                     *chatcheckpoint.Restore
	row                                       *events.Entry
	edit, available, restore, loading, saving bool
	preview                                   int
	text, question, command, failure          string
}

func (s *Shell) chatSupported(v *wsView, t *taskView) bool {
	return s.App != nil && !s.isRemote() && v != nil && v.ws.OwnerName() == workspace.Personal && t != nil &&
		!t.isTerminal() && !t.botTurn && !t.legacy && t.meta.Source == "" && t.meta.RuntimeKind() == "index" && strings.HasPrefix(t.meta.ID, "chat-") &&
		t.meta.HandedTo == "" && t.meta.HandedFrom == "" && t.meta.HeldBy == "" && t.meta.RepoSession == ""
}

func (s *Shell) chatReady(v *wsView, t *taskView) bool {
	return s.chatSupported(v, t) && !t.starting && !t.stopping && !t.session.Running() && t.session.AgentsRunning() == 0 &&
		!t.undoing && !t.merging && t.run == nil && len(t.queued) == 0 && len(t.steering) == 0 && t.pendingImmediate == "" && !v.waiting(t) && !s.waitingFor(v, t)
}

func (s *Shell) chatWorkspaceBusy(v *wsView, t *taskView) bool {
	for _, other := range v.tasks {
		if other != t && taskDir(v, other) == taskDir(v, t) && (other.starting || other.session.Running() || other.session.AgentsRunning() > 0 || other.undoing || other.merging || other.branch != nil && other.branch.saving) {
			return true
		}
	}
	return false
}

func (s *Shell) chatRestoring(v *wsView, t *taskView) bool {
	for _, other := range v.tasks {
		b := other.branch
		if b != nil && b.saving && b.plan.Rewind && (t == other || b.restore && taskDir(v, other) == taskDir(v, t)) {
			return true
		}
	}
	return false
}

func (s *Shell) chatCheckpoint(dir string, meta tasks.Task) string {
	if meta.Worktree != nil {
		dir = meta.Worktree.Dir()
	}
	id := "alcove-" + newID()
	if s.App.CaptureChatFiles(dir, id) {
		return id
	}
	return ""
}

func (s *Shell) chatUserActions(c *ui.Context, v *wsView, t *taskView, i int) {
	if t.branch != nil || !s.chatReady(v, t) || t.session.Entries[i].WorkRound != 0 {
		return
	}
	ui.Row(c).Gap(4).Children(func() {
		ui.Spacer(c)
		if smallButton(c, btnGhost, "回到这里").Clicked() {
			s.startChatAction(v, t, i, &chatAction{})
		}
		if smallButton(c, btnGhost, "编辑并重发").Clicked() {
			s.startChatAction(v, t, i, &chatAction{edit: true})
		}
	})
}

// A running reply is not a fork point. Earlier turns remain available even
// during streaming, including for /btw and /side.
func chatReply(t *taskView, start, end int) int {
	if end == len(t.session.Entries) && t.session.Running() {
		return -1
	}
	for i := end - 1; i >= start; i-- {
		row := t.session.Entries[i]
		if row.Kind == events.User {
			break
		}
		if row.Kind == events.Assistant && !row.Streaming && strings.TrimSpace(row.Text) != "" {
			return i
		}
	}
	return -1
}

func (s *Shell) chatReplyActions(c *ui.Context, v *wsView, t *taskView, start, end int) {
	if !s.chatSupported(v, t) || t.branch != nil {
		return
	}
	if i := chatReply(t, start, end); i >= 0 {
		ui.Row(c).Key("branch:" + t.session.Entries[i].Key).Children(func() {
			if smallButton(c, btnGhost, "从这条回复分叉").Tooltip("在同一目录中新建任务，保留到这条回复为止的上下文").Clicked() {
				s.startChatAction(v, t, i, &chatAction{})
			}
		})
	}
}

func (s *Shell) chatCommands(v *wsView, t *taskView, list []termsess.Command) []termsess.Command {
	if !s.chatSupported(v, t) {
		return list
	}
	list = slices.DeleteFunc(list, func(cmd termsess.Command) bool { return cmd.Name == "side" || cmd.Name == "btw" })
	return append(list, termsess.Command{Name: "side", Description: "从最近完成的回复另开任务提问"}, termsess.Command{Name: "btw", Description: "旁支提问，不加入主对话"})
}

func (s *Shell) sideQuestion(v *wsView, t *taskView, text string) bool {
	words := strings.Fields(text)
	if !s.chatSupported(v, t) || len(words) == 0 || (words[0] != "/side" && words[0] != "/btw") {
		return false
	}
	if t.branch == nil {
		for end := len(t.session.Entries); end > 0; {
			if i := chatReply(t, 0, end); i >= 0 {
				s.startChatAction(v, t, i, &chatAction{command: text, question: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), words[0]))})
				return true
			}
			for end > 0 {
				end--
				if t.session.Entries[end].Kind == events.User {
					break
				}
			}
		}
	}
	setDraft(&t.input, text)
	s.notice = "请等一条回复完成后再开旁支"
	return true
}

func (s *Shell) startChatAction(v *wsView, t *taskView, i int, b *chatAction) {
	if t.branch != nil || !s.chatSupported(v, t) {
		return
	}
	b.row = t.session.Entries[i]
	if b.row.Kind == events.User {
		if !s.chatReady(v, t) {
			return
		}
		if reason := s.layerPending(v, t, true); reason != "" {
			s.notice = reason
			return
		}
		b.text = b.row.Text
	}
	b.loading = true
	t.branch = b
	ws, meta, snap := v.ws.ID, t.meta, t.session.Snapshot()
	store := s.App.ChatFiles(taskDir(v, t))
	go func() {
		plan, err := s.App.PlanChat(ws, meta, snap, i)
		available := err == nil && plan.Rewind && store.Available(plan.MessageID)
		s.post(func() {
			if t.branch != b {
				return
			}
			b.loading = false
			if err != nil || !s.chatSupported(v, t) || v.tasks[meta.ID] != t {
				t.branch = nil
				if b.command != "" {
					setDraft(&t.input, strings.TrimSpace(t.input+"\n\n"+b.command))
				}
				if err != nil {
					s.notice = err.Error()
				}
				return
			}
			b.plan, b.available = plan, available
			if !plan.Rewind {
				s.publishChat(v, t, b)
			}
		})
	}()
}

func (s *Shell) previewChatFiles(v *wsView, t *taskView, b *chatAction) {
	b.loading = true
	store := s.App.ChatFiles(taskDir(v, t))
	id := b.plan.MessageID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		files, err := store.Prepare(ctx, id)
		s.post(func() {
			if t.branch != b {
				return
			}
			b.loading = false
			if err != nil {
				b.failure = "不能还原文件：" + err.Error()
				b.restore = false
				return
			}
			b.files = files
		})
	}()
}

func (s *Shell) chatActionCard(c *ui.Context, pal *palette, v *wsView, t *taskView) bool {
	b := t.branch
	if b == nil {
		return false
	}
	if b.row.Kind != events.User {
		ui.Text(c, "正在创建分叉任务…").FontSize(13).TextColor(pal.subtle)
		return false
	}
	cardBox(c, pal, cardPlain).Key("chat-rewind").Children(func() {
		ui.Column(c).Padding(12).Gap(8).Children(func() {
			confirm := "确认回退"
			if b.edit {
				confirm = "确认并重发"
			}
			ui.Text(c, "将删除这条消息和之后的全部对话").FontSize(14).FontWeight(600)
			if b.edit {
				areaField(c, pal, &b.text, btnM, !b.saving).Label("编辑消息").Lines(2, 6).AutoFocus()
			} else {
				ui.Text(c, "原文将放回输入框，保留已有草稿。").FontSize(13)
				ui.Text(c, singleLinePreview(b.text)).FontSize(13).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			}
			if b.available {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if toggle(c, &b.restore).Label("同时还原文件").Disabled(b.loading || b.saving).Changed() {
						b.failure = ""
						b.files = nil
						b.preview = 0
						if b.restore {
							s.previewChatFiles(v, t, b)
						}
					}
					ui.Text(c, "同时还原文件到发送前（保留暂存区）").FontSize(13)
				})
			} else if !b.loading {
				ui.Text(c, "没有可用的文件快照，保留当前文件。").FontSize(12).TextColor(pal.subtle)
			}
			if b.files != nil {
				ui.Text(c, fmt.Sprintf("将还原 %d 个文件，删除 %d 个新增文件，可能包含其他任务或手动修改。操作前会备份。", b.files.Changed()-b.files.Deleted, b.files.Deleted)).FontSize(13)
				if b.files.Changed() > 0 {
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						last := b.files.Changed() - 1
						if smallUsableButton(c, btnGhost, "上一个", b.preview > 0).Clicked() {
							b.preview = max(b.preview-1, 0)
						}
						if smallUsableButton(c, btnGhost, "下一个", b.preview < last).Clicked() {
							b.preview = min(b.preview+1, last)
						}
						name, remove := b.files.Change(b.preview)
						verb := "还原"
						if remove {
							verb = "删除"
						}
						ui.Text(c, fmt.Sprintf("%d/%d · %s %s", b.preview+1, last+1, verb, name)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(name).MinWidth(0).Grow(1)
					})
				}
			}
			if b.failure != "" {
				ui.Text(c, b.failure).FontSize(13).Selectable()
			}
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				if b.loading || b.saving {
					ui.Text(c, "正在处理…").FontSize(12).TextColor(pal.subtle)
				}
				ui.Spacer(c)
				if smallUsableButton(c, btnGhost, "取消", !b.saving).Clicked() {
					t.branch = nil
				}
				ok := !b.saving && !b.loading && b.plan != nil && (!b.restore || b.files != nil) && strings.TrimSpace(b.text) != ""
				if smallUsableButton(c, btnDanger, confirm, ok).Clicked() && ok {
					s.publishChat(v, t, b)
				}
			})
		})
	})
	return true
}

func (s *Shell) publishChat(v *wsView, t *taskView, b *chatAction) {
	if b.saving || !s.chatSupported(v, t) {
		return
	}
	rewind := b.plan.Rewind
	if rewind && (!s.chatReady(v, t) || !slices.Contains(t.session.Entries, b.row) || s.layerPending(v, t, true) != "") {
		b.failure = "任务状态已变化，请等任务结束后重新选择消息。"
		return
	}
	if b.restore && s.chatWorkspaceBusy(v, t) {
		b.failure = "同一目录还有任务在运行，请稍后再还原文件。"
		return
	}
	b.saving = true
	next := t.meta
	next.ID = "chat-" + newID()[:16]
	next.UpdatedAt = time.Now().UTC()
	if !rewind {
		next = tasks.Task{ID: next.ID, Title: "分叉 · " + taskTitle(t), Runtime: next.Runtime, Permission: next.Permission, Worktree: next.Worktree, CreatedAt: next.UpdatedAt, UpdatedAt: next.UpdatedAt}
		if b.command != "" {
			next.Title = "旁支 · " + taskTitle(t)
		}
	}
	ws, old := v.ws.ID, t.meta.ID
	var keys []string
	if rewind {
		keys = []string{ws + "\x00" + old, ws + "\x00" + old + "\x00meta"}
	}
	gen := s.saves.next()
	go func() {
		err := s.saves.remove(keys, gen, func() error { return s.App.PublishChat(b.plan, next, b.files) })
		s.post(func() {
			s.withLocalState(func() {
				if err != nil {
					b.saving = false
					if rewind {
						b.failure = err.Error()
						return
					}
					t.branch = nil
					s.notice = err.Error()
					if b.command != "" {
						setDraft(&t.input, b.command)
					}
					return
				}
				t.branch = nil
				focused := v.current == old
				if rewind {
					s.removeTaskView(v, t)
				}
				s.index[ws] = append(s.index[ws], next)
				n := s.addTask(v, next)
				if focused {
					if s.isRemote() || s.page != pageWS+ws {
						v.current = next.ID
					} else {
						s.openTask(v, next.ID)
					}
				}
				if rewind {
					s.staleFiles(v.ws.Dir)
					composerAttach[&n.input] = composerAttach[&t.input]
					delete(composerAttach, &t.input)
					n.input = t.input
					if !b.edit {
						if n.input != "" {
							n.input += "\n\n"
						}
						setDraft(&n.input, n.input+b.text)
						return
					}
					s.sendLocalWithMode(v, n, b.text, "", true, nil)
				} else if b.question != "" {
					s.sendLocalWithMode(v, n, b.question, "", true, nil)
				}
			})
		})
	}()
}
