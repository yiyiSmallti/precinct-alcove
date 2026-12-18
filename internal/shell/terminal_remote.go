package shell

// Terminal sessions over the encrypted mesh channel (ADR 0014 phase 3):
// exposes live terminal sessions to remote controllers (mobile) so they can
// read the conversation view, answer PermissionRequest/AskUserQuestion hooks,
// send messages or stop a turn, and watch the raw terminal screen read-only
// via MyGo's terminal.Mirror over alcove-e2ee/1.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type termWatcherKey struct {
	peerID    string
	wsID      string
	sessionID string
}

type termWatcher struct {
	mirror *vterm.Mirror
	stop   chan struct{}
	once   sync.Once
	watch  uint64 // the watch's number (termWatchTurn.gen), on each frame
	conn   uint64 // the connection that asked for it (jsonrpc.Order.Conn)
}

func (w *termWatcher) close() {
	w.once.Do(func() {
		close(w.stop)
		if w.mirror != nil {
			w.mirror.Close()
		}
	})
}

// termConversationSnapshot returns an events.Snapshot for tk's conversation
// with a monotonically increasing Seq (must be called under s.mu).
func (s *Shell) termConversationSnapshot(tk *taskView) events.Snapshot {
	ts := tk.term
	seq := 0
	if ts != nil {
		seq = ts.convSeq
		if seq < len(ts.conv.Entries) {
			seq = len(ts.conv.Entries)
		}
	}
	snap := events.Snapshot{Title: tk.meta.Title, Seq: seq}
	if ts != nil && ts.conv != nil {
		for _, e := range ts.conv.Entries {
			snap.Entries = append(snap.Entries, e.SnapshotEntry())
		}
	}
	return snap
}

// termRemoteInfo summarizes a terminal session's live state for remote
// controllers (must be called under s.mu).
func (s *Shell) termRemoteInfo(v *wsView, tk *taskView) mesh.TerminalSessionInfo {
	meta := tk.meta.Terminal
	ts := tk.term
	info := mesh.TerminalSessionInfo{
		WorkspaceID: v.ws.ID,
		SessionID:   tk.meta.ID,
		Program:     meta.Program,
		Status:      "exited",
	}
	if ts == nil {
		if s.App != nil {
			_, info.HasHistory = s.App.LoadTerminalHistory(tk.meta.ID)
		}
		return info
	}
	info.Alive = ts.alive()
	info.NeedsTerminal = ts.needsTerminal
	info.Why = ts.why
	info.Unreadable = ts.unreadable
	if why := ts.acpWaits(); why != "" {
		info.NeedsTerminal, info.Why = true, why
	}
	info.Ready = ts.alive() && ts.sessionStarted && !ts.needsTerminal
	info.Draft = ts.term != nil && ts.draft.Held()
	if ts.term != nil {
		info.Cols, info.Rows = ts.term.Size()
	} else if len(ts.exitHistory) > 0 {
		info.HasHistory = true
	} else if s.App != nil {
		_, info.HasHistory = s.App.LoadTerminalHistory(tk.meta.ID)
	}
	switch {
	case ts.launching:
		info.Status = "launching"
	case !ts.alive():
		info.Status = "exited"
	case v.waiting(tk):
		info.Status = "waiting"
	case tk.session.Running():
		info.Status = "running"
	default:
		info.Status = "idle"
	}
	return info
}

// notifyTerminalRemote pushes a terminal session's current state (and, when
// includeSnapshot is set, its conversation entries) to connected controllers.
// Must be called under s.mu.
func (s *Shell) notifyTerminalRemote(v *wsView, tk *taskView, includeSnapshot bool) {
	if s.App == nil || v == nil || tk == nil || !tk.isTerminal() {
		return
	}
	info := s.termRemoteInfo(v, tk)
	var snap *events.Snapshot
	if includeSnapshot && (tk.isACP() || termsess.Rich(tk.meta.Terminal.Program)) {
		cp := s.termConversationSnapshot(tk)
		snap = &cp
	}
	s.App.BroadcastTerminalUpdate(v.ws.ID, tk.meta.ID, info, snap)
}

// remotePermissionReason formats a terminal PermissionRequest's reason for
// remote controllers (mobile ApprovalCard splits on "：" into summary + code).
func remotePermissionReason(program, tool string, input json.RawMessage) string {
	base := permissionReason(tool, input)
	var m map[string]any
	_ = json.Unmarshal(input, &m)
	str := func(k string) string { x, _ := m[k].(string); return strings.TrimSpace(x) }
	detail := ""
	switch {
	case str("command") != "":
		detail = clip(str("command"), 2000)
	case str("file_path") != "":
		detail = str("file_path")
	case str("plan") != "":
		detail = clip(str("plan"), 2000)
	}
	if base != "" && detail != "" {
		return base + "：" + detail
	}
	if detail != "" {
		return termsess.Title(program) + " 在终端里请求：" + detail
	}
	if base != "" {
		return base
	}
	return termsess.Title(program) + " 在终端里请求权限"
}

// RemoteTerminalInfos implements app.TerminalHost.
func (s *Shell) RemoteTerminalInfos() []mesh.TerminalSessionInfo {
	var out []mesh.TerminalSessionInfo
	s.now(func() {
		s.withLocalState(func() {
			for _, v := range s.views {
				for _, tk := range v.tasks {
					if tk.isTerminal() {
						out = append(out, s.termRemoteInfo(v, tk))
					}
				}
			}
		})
	})
	return out
}

// RemoteTerminalSnapshot implements app.TerminalHost.
func (s *Shell) RemoteTerminalSnapshot(wsID, sessionID string) (events.Snapshot, bool) {
	var snap events.Snapshot
	found := false
	s.now(func() {
		s.withLocalState(func() {
			v := s.views[wsID]
			if v == nil {
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || !tk.isTerminal() || tk.term == nil || tk.term.conv == nil {
				return
			}
			if len(tk.term.conv.Entries) == 0 && !tk.term.alive() {
				return // fall back to saved conversation.json if not loaded yet
			}
			snap = s.termConversationSnapshot(tk)
			found = true
		})
	})
	return snap, found
}

// RemoteTerminalSend implements app.TerminalHost: pastes text + Enter into a
// live terminal session's TUI, obeying the same guards as desktop's composer.
func (s *Shell) RemoteTerminalSend(ctx context.Context, wsID, sessionID, text string) error {
	var err error
	s.now(func() {
		s.withLocalState(func() {
			v := s.views[wsID]
			if v == nil {
				err = errors.New("找不到工作区")
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || !tk.isTerminal() {
				err = errors.New("找不到终端会话")
				return
			}
			if tk.meta.Terminal.Program == termsess.Shell {
				err = errors.New("普通终端暂不支持从手机发送输入")
				return
			}
			ts := tk.term
			if s.wakeTask(v, tk, text) {
				return // asleep: it resumes, then takes the text
			}
			if tk.isACP() {
				if err = acpBlocked(tk); err == nil {
					s.sendACP(v, tk, text, nil)
				}
				return
			}
			switch {
			case ts == nil || ts.term == nil:
				err = errors.New("终端会话已退出，请在电脑上点「继续」重新打开")
				return
			case ts.needsTerminal:
				why := "终端正在等待操作，请在电脑终端里处理"
				if ts.why != "" {
					why += "：" + ts.why
				}
				err = errors.New(why)
				return
			case !ts.sessionStarted:
				err = fmt.Errorf("%s 正在启动，准备好就能发", termsess.Title(tk.meta.Terminal.Program))
				return
			case app.IsUnattended(ctx) && ts.draft.Held():
				err = app.ErrTerminalDraft
				return
			}
			// Paste remote text directly without touching desktop draft
			// attachments or input state.
			s.terminalPaste(v, tk, []string{text}, false)
		})
	})
	return err
}

var _ app.TerminalController = (*Shell)(nil)

// RemoteTerminalInput implements app.TerminalController: writes the bytes of
// keys another device typed into a live session's terminal, as the
// window's own terminal view does, so a phone can answer a dialog of the
// TUI or drive a shell.
func (s *Shell) RemoteTerminalInput(wsID, sessionID string, data []byte) error {
	var (
		err   error
		term  *vterm.Terminal
		draft *termsess.Draft
		seen  bool
	)
	s.now(func() {
		s.withLocalState(func() {
			v := s.views[wsID]
			if v == nil {
				err = errors.New("找不到工作区")
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || !tk.isTerminal() {
				err = errors.New("找不到终端会话")
				return
			}
			if tk.isACP() {
				err = errors.New("这个会话是原生对话，没有终端画面，直接发消息就行")
				return
			}
			if tk.term == nil || tk.term.term == nil {
				err = errors.New("终端会话已退出")
				return
			}
			term, draft = tk.term.term, tk.term.draft
			seen = progstatus.Supported || tk.term.link != nil
		})
	})
	if err != nil {
		return err
	}
	term.Send(data)
	sentApart(draft, data, seen)
	return nil
}

// RemoteTerminalClear clears a live session's terminal for another device that
// shows it, as 清空 in this window does.
func (s *Shell) RemoteTerminalClear(wsID, sessionID string) error {
	err := errors.New("终端会话已退出")
	s.now(func() {
		s.withLocalState(func() {
			v := s.views[wsID]
			if v == nil {
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || tk.term == nil || tk.term.term == nil {
				return
			}
			err = nil
			if link := tk.term.link; link != nil {
				// The daemon's terminal clears; this one shows its frames.
				link.Clear(vterm.ClearScreen)
				tk.termTools.cleared(tk.term.term)
				return
			}
			if tk.term.term.ClearScreen() {
				tk.term.marks.Clear()
				tk.termTools.cleared(tk.term.term)
			}
		})
	})
	return err
}

// RemoteTerminalResume implements app.TerminalController: opens again a
// session whose program ended, as its 继续 button does. A session that runs
// or is starting is left alone.
func (s *Shell) RemoteTerminalResume(ctx context.Context, wsID, sessionID string) error {
	var err error
	var resumed *taskView
	s.now(func() {
		s.withLocalState(func() {
			v := s.view(wsID)
			if v == nil {
				err = errors.New("找不到工作区")
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || !tk.isTerminal() {
				err = errors.New("找不到终端会话")
				return
			}
			ts, meta := tk.term, tk.meta.Terminal
			switch {
			case ts == nil:
				err = errors.New("终端会话还没准备好")
				return
			case ts.alive() || ts.launching:
				return
			case !meta.Exited:
				return
			case tk.meta.HandedTo != "":
				err = errors.New("这个会话已交给别的会话接着做")
				return
			case s.linkedTask(v, tk) != nil:
				err = errors.New("这个会话已转成任务，请在电脑上从任务里打开")
				return
			}
			resumed = tk
			s.launchDeviceTerminal(v, tk, meta.Program != termsess.Shell && meta.AgentSession != "", false, "")
		})
	})
	if resumed != nil {
		_, err = s.waitDesktopTerminal(ctx, wsID, resumed)
	}
	return err
}

// RemoteTerminalStop implements app.TerminalHost: sends the interrupt key (Esc)
// to a live terminal session.
func (s *Shell) RemoteTerminalStop(_ context.Context, wsID, sessionID string) (bool, error) {
	stopped := false
	s.now(func() {
		s.withLocalState(func() {
			v := s.views[wsID]
			if v == nil {
				return
			}
			tk := v.tasks[sessionID]
			if tk == nil || !tk.isTerminal() || !tk.term.alive() || tk.isACP() && !tk.session.Running() {
				return
			}
			s.terminalStop(tk)
			stopped = true
		})
	})
	return stopped, nil
}

// termWatchTurn is one watch or unwatch request of a key: gen counts them,
// order is where the request came on its connection.
type termWatchTurn struct {
	gen   uint64
	order jsonrpc.Order
}

// errWatchSuperseded answers a watch that a later watch or unwatch of the
// same peer and session overtook.
var errWatchSuperseded = errors.New("这次画面订阅已被之后的订阅或取消取代")

// claimTerminalWatch makes the request ctx answers key's latest, unless a
// request the peer sent after it was already taken (requests are answered
// concurrently, so an unwatch can be handled before the watch sent ahead
// of it). Taking the turn takes key's watcher out under the same lock, so
// the caller stops only the watcher of the turns before its own: one a
// later watch installs is that watch's.
func (s *Shell) claimTerminalWatch(ctx context.Context, key termWatcherKey) (termWatchTurn, bool) {
	order := jsonrpc.RequestOrder(ctx)
	s.termWatchMu.Lock()
	t := s.termWatchTurns[key]
	// A request of a connection that already closed takes no turn: the
	// peer may be watching on a newer one.
	if order.Before(t.order) || order.Ended() {
		s.termWatchMu.Unlock()
		return t, false
	}
	t = termWatchTurn{gen: t.gen + 1, order: order}
	if s.termWatchTurns == nil {
		s.termWatchTurns = map[termWatcherKey]termWatchTurn{}
	}
	s.termWatchTurns[key] = t
	prev := s.termWatchers[key]
	delete(s.termWatchers, key)
	s.termWatchMu.Unlock()
	if prev != nil {
		prev.close()
	}
	return t, true
}

// RemoteTerminalWatch implements app.TerminalHost: subscribes or unsubscribes a
// remote peer to read-only Mirror VT frames of a terminal session. A peer's
// watch and unwatch requests of a session take effect in the order it sent
// them. The answer and every frame of a watch carry its number (Watch), so
// the peer tells a newer watch's frames from those of one before.
func (s *Shell) RemoteTerminalWatch(ctx context.Context, peerID, wsID, sessionID string, watch bool) (mesh.TerminalWatchResponse, error) {
	key := termWatcherKey{peerID: peerID, wsID: wsID, sessionID: sessionID}
	if watch {
		time.Sleep(e2eDelay("ALCOVE_E2E_WATCH_DELAY"))
	}
	turn, latest := s.claimTerminalWatch(ctx, key)
	if !watch {
		time.Sleep(e2eDelay("ALCOVE_E2E_UNWATCH_DELAY"))
		return mesh.TerminalWatchResponse{WorkspaceID: wsID, SessionID: sessionID}, nil
	}
	if !latest {
		return mesh.TerminalWatchResponse{}, errWatchSuperseded
	}

	var term *vterm.Terminal
	var hist []byte
	var found, native, alive bool
	s.now(func() {
		s.withLocalState(func() {
			if v := s.views[wsID]; v != nil {
				if tk := v.tasks[sessionID]; tk != nil && tk.isTerminal() {
					found, native, alive = true, tk.isACP(), tk.term.alive()
					if tk.term != nil {
						term, hist = tk.term.term, tk.term.exitHistory
					}
				}
			}
		})
	})
	if !found && s.App != nil {
		if saved, ok := s.App.Tasks.Get(wsID, sessionID); ok && saved.IsTerminal() {
			found = true
		}
	}
	if !found {
		return mesh.TerminalWatchResponse{}, errors.New("找不到终端会话")
	}

	if native {
		// No program draws here: the screen says so instead of standing empty.
		return mesh.TerminalWatchResponse{WorkspaceID: wsID, SessionID: sessionID, Alive: alive, Cols: 80, Rows: 24,
			Data: []byte("这个会话是原生对话，没有终端画面。\r\n请回到对话里查看。\r\n"), Seq: 1, Watch: turn.gen}, nil
	}
	if term == nil {
		// The scrollback kept at exit is the last screen even while it is
		// still being saved over the previous run's history.vt.
		if len(hist) == 0 && s.App != nil {
			hist, _ = s.App.LoadTerminalHistory(sessionID)
		}
		return mesh.TerminalWatchResponse{
			WorkspaceID: wsID,
			SessionID:   sessionID,
			Alive:       false,
			Cols:        80,
			Rows:        24,
			Data:        hist,
			Seq:         1,
			Watch:       turn.gen,
		}, nil
	}

	m, err := term.NewMirror()
	if err != nil {
		return mesh.TerminalWatchResponse{}, fmt.Errorf("打开终端镜像失败：%w", err)
	}
	cols, rows := term.Size()
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	frame, _ := m.Frame()

	w := &termWatcher{mirror: m, stop: make(chan struct{}), watch: turn.gen, conn: turn.order.Conn()}
	s.termWatchMu.Lock()
	if s.termWatchTurns[key] != turn || turn.order.Ended() {
		// An unwatch (or a newer watch) came while this one was prepared,
		// or its connection closed (and its watchers were stopped).
		s.termWatchMu.Unlock()
		w.close()
		return mesh.TerminalWatchResponse{}, errWatchSuperseded
	}
	if s.termWatchers == nil {
		s.termWatchers = map[termWatcherKey]*termWatcher{}
	}
	// No other watcher of key: a turn after this one would have changed it.
	s.termWatchers[key] = w
	s.termWatchMu.Unlock()

	go s.runTerminalWatcher(key, w, term)

	return mesh.TerminalWatchResponse{
		WorkspaceID: wsID,
		SessionID:   sessionID,
		Alive:       true,
		Cols:        cols,
		Rows:        rows,
		Data:        frame,
		Seq:         1,
		Watch:       turn.gen,
	}, nil
}

func (s *Shell) runTerminalWatcher(key termWatcherKey, w *termWatcher, term *vterm.Terminal) {
	defer func() {
		s.removeTerminalWatcher(key, w)
		w.close()
	}()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	seq := uint64(1)
	sendFrame := func(data []byte, exited bool) bool {
		if len(data) == 0 && !exited {
			return true
		}
		cols, rows := term.Size()
		if cols <= 0 {
			cols = 80
		}
		if rows <= 0 {
			rows = 24
		}
		seq++
		if s.App == nil {
			return false
		}
		return s.App.NotifyTerminalFrame(key.peerID, mesh.TerminalFramePush{
			WorkspaceID: key.wsID,
			SessionID:   key.sessionID,
			Cols:        cols,
			Rows:        rows,
			Data:        data,
			Seq:         seq,
			Exited:      exited,
			Watch:       w.watch,
		})
	}
	for {
		select {
		case <-w.stop:
			return
		case <-term.Done():
			final, _ := w.mirror.Frame()
			sendFrame(final, true)
			return
		case <-tick.C:
			frame, _ := w.mirror.Frame()
			if len(frame) > 0 && !sendFrame(frame, false) {
				return
			}
		}
	}
}

func (s *Shell) removeTerminalWatcher(key termWatcherKey, w *termWatcher) {
	s.termWatchMu.Lock()
	if s.termWatchers[key] == w {
		delete(s.termWatchers, key)
	}
	s.termWatchMu.Unlock()
}

// stopTerminalWatchersForConn stops the watchers peerID's connection conn
// asked for, once it closed (mesh OnInboundClosed). Those of a newer
// connection of the peer are its own and stay: the peer may have
// reconnected and watched again before this one's end was handled. Watch
// numbers go on, so a frame still under way from this connection is never
// taken for one of the next; a watch of this connection still being
// prepared is refused when it is installed (its Order has Ended).
func (s *Shell) stopTerminalWatchersForConn(peerID string, conn uint64) {
	time.Sleep(e2eDelay("ALCOVE_E2E_CLOSE_CLEANUP_DELAY"))
	var closing []*termWatcher
	s.termWatchMu.Lock()
	for k, w := range s.termWatchers {
		if k.peerID == peerID && w.conn == conn {
			closing = append(closing, w)
			delete(s.termWatchers, k)
		}
	}
	s.termWatchMu.Unlock()
	for _, w := range closing {
		w.close()
	}
}

func (s *Shell) stopAllTerminalWatchers() {
	var closing []*termWatcher
	s.termWatchMu.Lock()
	for k, w := range s.termWatchers {
		closing = append(closing, w)
		delete(s.termWatchers, k)
	}
	s.termWatchMu.Unlock()
	for _, w := range closing {
		w.close()
	}
}

// termWatchState is the remote terminal watchers kept on Shell.
type termWatchState struct {
	termWatchMu  sync.Mutex // guards termWatchers and termWatchTurns
	termWatchers map[termWatcherKey]*termWatcher
	// termWatchTurns is the latest watch or unwatch request of each key,
	// so an earlier one still being answered does not undo it.
	termWatchTurns map[termWatcherKey]termWatchTurn
}
