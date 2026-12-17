package shell

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Rewinds and forks across devices (remote.task.chat). The device that
// runs a task cuts its conversation: a window showing it asks; a device
// asked does it as its own user would, with its own window when it has
// one, and leaves the files as they are.

// rebuiltNote says a rewound task goes on in a session started anew.
func (s *Shell) rebuiltNote(c *ui.Context, pal *palette, t *taskView) {
	if !t.meta.Rebuilt {
		return
	}
	note := tx("执行者不支持回退会话，这是重建的新会话，之前的对话随第一条消息带上")
	ui.Text(c, note).Key("rebuilt").FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(note)
}

// chatRequest names row of t's conversation for the device that runs it.
func chatRequest(ws string, t *taskView, row *events.Entry) mesh.TaskChatRequest {
	req := mesh.TaskChatRequest{WorkspaceID: ws, SessionID: t.meta.ID, Kind: row.Kind, Text: row.Text}
	for _, e := range t.session.Entries {
		if e == row {
			break
		}
		if !e.Streaming && e.Kind == row.Kind && e.Text == row.Text {
			req.Nth++
		}
	}
	return req
}

// publishRemoteChat asks the device the window shows to cut t, then sends
// the edited message to the task that goes on.
func (s *Shell) publishRemoteChat(v *wsView, t *taskView, b *chatAction) {
	rc := s.remote.activeClient
	if rc == nil || !s.chatRemote() {
		b.failure = tx("和那台设备的连接已断开")
		return
	}
	rewind := b.row.Kind == events.User
	if rewind && !s.chatReady(v, t) {
		b.failure = tx("任务状态已变化，请等任务结束后重新选择消息。")
		return
	}
	b.saving = true
	ws, req := v.ws.ID, chatRequest(v.ws.ID, t, b.row)
	focused := v.current == t.meta.ID
	text := strings.TrimSpace(b.text)
	if b.edit && len(b.attached) > 0 {
		// The files are on that device already, where the message goes.
		text += "\n\n" + attachHead + "\n- " + strings.Join(b.attached, "\n- ")
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		var resp mesh.TaskChatResponse
		err := rc.Call(ctx, mesh.MethodTaskChat, req, &resp)
		sendErr := error(nil)
		if err == nil && rewind && b.edit && text != "" {
			sendErr = rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: ws, SessionID: resp.SessionID, Text: text}, nil)
		}
		s.post(func() {
			b.saving = false
			if err != nil {
				if rewind {
					b.failure = tx("没能回退：") + describe(err)
					return
				}
				t.branch = nil
				s.notice = tx("没能分叉：") + describe(err)
				return
			}
			t.branch = nil
			if vv := s.views[ws]; vv != nil {
				if focused {
					vv.pendingCurrent = resp.SessionID
				}
				if rewind && !b.edit {
					vv.pendingDraft = b.text
				}
			}
			switch {
			case sendErr != nil:
				s.notice = tx("已回退，但重发失败：") + describe(sendErr)
			case resp.Rebuilt:
				s.notice = tx("执行者不支持分叉会话，已开新会话并带上之前的对话")
			}
			s.refreshActiveRemote()
		})
	}()
}

// RemoteChat does a rewind or fork another device asked for (app's
// ChatServer). The window must show this device's own tasks: their views
// are the ones to change.
func (s *Shell) RemoteChat(ctx context.Context, req mesh.TaskChatRequest) (mesh.TaskChatResponse, error) {
	reply := make(chan chatPeerReply, 1)
	s.post(func() {
		fail := func(err error) { reply <- chatPeerReply{err: err} }
		if s.isRemote() {
			fail(errors.New(tx("那台设备的窗口正在查看别的设备，请稍后再试")))
			return
		}
		v := s.views[req.WorkspaceID]
		var t *taskView
		if v != nil {
			t = v.tasks[req.SessionID]
		}
		if t == nil || t.branch != nil || !s.chatSupported(v, t) {
			fail(errors.New(tx("这个任务现在不能回退或分叉")))
			return
		}
		at := -1
		n := 0
		for i, e := range t.session.Entries {
			if e.Streaming || e.Kind != req.Kind || e.Text != req.Text {
				continue
			}
			if n == req.Nth {
				at = i
				break
			}
			n++
		}
		if at < 0 {
			fail(errors.New(tx("会话记录与当前对话不一致，请重新打开后再试")))
			return
		}
		if req.Kind == events.User && !s.chatReady(v, t) {
			fail(errors.New(tx("任务正在执行，等这一轮结束后再试")))
			return
		}
		if req.Kind == events.Assistant && chatReply(t, at, at+1) != at {
			fail(errors.New(tx("这条回复还没完成")))
			return
		}
		s.startChatAction(v, t, at, &chatAction{peer: reply})
		if t.branch == nil {
			select {
			case reply <- chatPeerReply{err: errors.New(tx("这个任务现在不能回退或分叉"))}:
			default:
			}
		}
	})
	select {
	case r := <-reply:
		return r.resp, r.err
	case <-ctx.Done():
		return mesh.TaskChatResponse{}, ctx.Err()
	}
}

var _ app.ChatServer = (*Shell)(nil)
