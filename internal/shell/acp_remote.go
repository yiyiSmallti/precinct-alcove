package shell

// ACP sessions as another device (a phone) and 待处理 see them: what state a
// session is in, the permission requests it waits on, and why a message
// cannot go in right now.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/acp"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// acpAsk is a permission request the agent waits on. done is closed once it
// is settled, whoever settled it.
type acpAsk struct {
	req    acp.Permission
	answer chan string
	ctx    context.Context
	id     string
	at     time.Time
	done   chan struct{}
	// finish takes the request back from the other devices it was shown on,
	// and says when one of them had answered it first; nil when they cannot
	// answer it.
	finish func() (app.RemoteApprovalAnswer, bool)
}

// title is what the agent wants to do, in its own words.
func (k *acpAsk) title() string {
	for _, t := range []string{k.req.ToolCall.Title, k.req.ToolCall.Kind} {
		if strings.TrimSpace(t) != "" {
			return t
		}
	}
	return "执行一步操作"
}

// detail is the command or files of the request, "" when it names none.
func (k *acpAsk) detail() string {
	var in struct {
		Command  json.RawMessage `json:"command"`
		FilePath string          `json:"file_path"`
	}
	_ = json.Unmarshal(k.req.ToolCall.RawInput, &in)
	var line string
	var words []string
	switch {
	case json.Unmarshal(in.Command, &line) == nil && line != "":
		return line
	case json.Unmarshal(in.Command, &words) == nil && len(words) > 0:
		return strings.Join(words, " ")
	case in.FilePath != "":
		return in.FilePath
	}
	var paths []string
	for _, l := range k.req.ToolCall.Locations {
		paths = append(paths, l.Path)
	}
	if len(paths) > 0 {
		return strings.Join(paths, "\n")
	}
	if raw := strings.TrimSpace(string(k.req.ToolCall.RawInput)); raw != "null" && raw != "{}" {
		return raw
	}
	return ""
}

// option is the id of the request's option of one of kinds, the first that
// it offers.
func (k *acpAsk) option(kinds ...string) string {
	for _, kind := range kinds {
		for _, o := range k.req.Options {
			if o.Kind == kind && o.OptionID != "" {
				return o.OptionID
			}
		}
	}
	return ""
}

// acpAsked shows a permission request: on its task's page, in 待处理 and on
// the devices that control this one. Those say only yes (this once) or no,
// so a request without 允许一次 is answered on this computer.
func (s *Shell) acpAsked(v *wsView, tk *taskView, a *acpState, ask *acpAsk) {
	ask.id, ask.at, ask.done = "acp-ask-"+newID()[:12], time.Now(), make(chan struct{})
	a.asks = append(a.asks, ask)
	if s.App != nil && ask.option("allow_once") != "" {
		reason := ask.title()
		if d := ask.detail(); d != "" {
			reason += "：" + clip(d, 2000)
		}
		remote, finish := s.App.TrackExternalApproval(v.ws.ID, "terminal:"+tk.meta.ID, alrt.ApprovalRequest{
			RequestID: ask.id, SessionID: tk.meta.ID, ToolName: ask.title(), CallID: ask.req.ToolCall.ToolCallID, Reason: reason})
		ask.finish = finish
		go func() {
			select {
			case ans := <-remote:
				s.post(func() {
					s.withLocalState(func() { s.acpAnswerRemote(v, tk, a, ask, ans) })
				})
			case <-ask.ctx.Done():
				// The turn was stopped: nobody's answer counts any more.
				s.post(func() { s.withLocalState(func() { s.acpDrop(v, tk, a, ask) }) })
			case <-ask.done:
			}
		}()
	} else {
		// Nothing above tells the desktop of a request only this computer answers.
		s.notifyTerminalTurn(tk, true)
	}
	s.acpPush(v, tk)
}

// acpAnswer gives the agent the user's choice: one of the request's options,
// or "" to call the request off.
func (s *Shell) acpAnswer(v *wsView, tk *taskView, a *acpState, ask *acpAsk, option string) {
	if !a.settle(ask) {
		return
	}
	if ans, won := ask.remoteWon(); won {
		s.acpDecided(v, tk, ask, ask.choice(ans.Outcome), ans.DeviceName)
		return
	}
	s.acpDecided(v, tk, ask, option, "")
}

// acpAnswerRemote is acpAnswer for another device's answer.
func (s *Shell) acpAnswerRemote(v *wsView, tk *taskView, a *acpState, ask *acpAsk, ans app.RemoteApprovalAnswer) {
	if a.settle(ask) {
		ask.remoteWon()
		s.acpDecided(v, tk, ask, ask.choice(ans.Outcome), ans.DeviceName)
	}
}

// acpDrop takes away a request the agent no longer waits on.
func (s *Shell) acpDrop(v *wsView, tk *taskView, a *acpState, ask *acpAsk) {
	if a.settle(ask) {
		ask.remoteWon()
		s.acpPush(v, tk)
	}
}

// choice is the option another device's answer stands for. A refusal the
// agent offers no 拒绝一次 for calls the request off; it never turns into a
// standing one.
func (k *acpAsk) choice(outcome string) string {
	if outcome == alrt.AllowedOnce {
		return k.option("allow_once")
	}
	return k.option("reject_once")
}

func (k *acpAsk) remoteWon() (app.RemoteApprovalAnswer, bool) {
	if k.finish == nil {
		return app.RemoteApprovalAnswer{}, false
	}
	return k.finish()
}

// settle takes ask off the list, and reports whether it was still on it.
func (a *acpState) settle(ask *acpAsk) bool {
	for i, x := range a.asks {
		if x == ask {
			a.asks = append(a.asks[:i:i], a.asks[i+1:]...)
			close(ask.done)
			return true
		}
	}
	return false
}

// dropAsks settles every request left when a turn or the connection ends.
func (a *acpState) dropAsks() {
	for len(a.asks) > 0 {
		ask := a.asks[0]
		a.settle(ask)
		ask.remoteWon()
	}
}

func (s *Shell) acpDecided(v *wsView, tk *taskView, ask *acpAsk, option, device string) {
	if ask.ctx.Err() != nil {
		s.acpPush(v, tk)
		return
	}
	ask.answer <- option
	outcome := "deny"
	for _, o := range ask.req.Options {
		if option != "" && o.OptionID == option && strings.HasPrefix(o.Kind, "allow_") {
			outcome = "allow"
		}
	}
	if device == "" {
		device = s.localDevice()
	}
	s.termDecide(v, tk, termsess.Decision{WorkspaceID: v.ws.ID, SessionID: tk.meta.Terminal.RepoSession, RequestID: ask.req.ToolCall.ToolCallID,
		Tool: ask.title(), Input: ask.req.ToolCall.RawInput, Device: device, AnsweredIn: "alcove", Outcome: outcome})
	s.acpPush(v, tk)
}

// acpPushEvery is how often a reply that streams in goes to other devices:
// each push carries the whole conversation.
const acpPushEvery = 300 * time.Millisecond

// acpPush tells the devices that control this one the session's state and
// conversation now; acpPushSoon does within acpPushEvery.
func (s *Shell) acpPush(v *wsView, tk *taskView) {
	if tk.term != nil {
		tk.term.convSeq++
	}
	s.notifyTerminalRemote(v, tk, true)
}

func (s *Shell) acpPushSoon(v *wsView, tk *taskView, a *acpState) {
	if a.pushing {
		return
	}
	a.pushing = true
	time.AfterFunc(acpPushEvery, func() {
		s.post(func() {
			s.withLocalState(func() {
				a.pushing = false
				if tk.term != nil && tk.term.acp == a {
					s.notifyTerminalRemote(v, tk, true)
				}
			})
		})
	})
}

// acpWaits is why an ACP session waits for the user at this computer, ""
// when it does not, or another device can answer it.
func (ts *termState) acpWaits() string {
	if ts.acp != nil {
		for _, ask := range ts.acp.asks {
			if ask.finish == nil {
				return "在电脑上选择怎么授权「" + clip(ask.title(), 80) + "」"
			}
		}
	}
	return ""
}

// acpBlocked is why a message cannot go to an ACP session now, nil when it
// can.
func acpBlocked(tk *taskView) error {
	ts := tk.term
	title := termsess.Title(tk.meta.Terminal.Program)
	switch {
	case tk.meta.HandedTo != "":
		return errors.New("这个会话已交给别的会话接着做")
	case ts != nil && ts.launching:
		return errors.New(title + " 正在连接，连上就能发")
	case !ts.alive():
		return errors.New(title + " 没有连接，请先点「继续」")
	case len(ts.acp.asks) > 0:
		return errors.New(title + " 在等你授权，先处理那个请求")
	case tk.session.Running():
		return errors.New(title + " 正在回复，等这一轮结束再发")
	case ts.acp.switching:
		return errors.New("正在切换模式或模型，稍后再发")
	}
	return nil
}

// acpAskCard is a permission request with the agent's own options.
func (s *Shell) acpAskCard(c *ui.Context, pal *palette, v *wsView, tk *taskView, a *acpState, ask *acpAsk) {
	req := ask.req
	cardBox(c, pal, cardPlain).Key("acp-ask:" + ask.id).Padding(12).Gap(8).Children(func() {
		ui.Text(c, tx("请求权限 · ")+tx(ask.title())).FontSize(13).Bold()
		if len(req.ToolCall.RawInput) > 0 {
			codeBox(c, pal, string(req.ToolCall.RawInput), true)
		}
		for _, l := range req.ToolCall.Locations {
			ui.Text(c, l.Path).FontSize(12).Selectable()
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			for _, o := range req.Options {
				label := map[string]string{"allow_once": "允许一次", "allow_always": "始终允许", "reject_once": "拒绝一次", "reject_always": "始终拒绝"}[o.Kind]
				if label == "" {
					continue
				}
				shown := tx(label)
				if o.Name != "" && o.Name != label {
					shown += " · " + o.Name
				}
				if smallButton(c, btnSecondary, shown).Key(o.OptionID).Clicked() {
					s.acpAnswer(v, tk, a, ask, o.OptionID)
				}
			}
			if smallButton(c, btnGhost, tx("取消请求")).Clicked() {
				s.acpAnswer(v, tk, a, ask, "")
			}
		})
	})
}

// acpEntries are the permission requests of tk on 待处理.
func (s *Shell) acpEntries(v *wsView, tk *taskView) []inboxEntry {
	if tk.term == nil || tk.term.acp == nil {
		return nil
	}
	var out []inboxEntry
	a, id := tk.term.acp, tk.meta.ID
	for _, ask := range a.asks {
		sum := ask.detail()
		if sum == "" {
			sum = tx(ask.title())
		}
		out = append(out, inboxEntry{
			key:     "acp:" + ask.id,
			kind:    kindApproval,
			session: tk,
			face:    s.taskFace(tk),
			who:     termsess.Title(tk.meta.Terminal.Program),
			task:    s.wsName(v.ws) + " · " + taskTitle(tk),
			labels:  s.waitingLabels(v, id),
			branch:  s.waitingBranch(v, id),
			at:      ask.at,
			title:   tx("请求权限 · ") + tx(ask.title()),
			sum:     oneLine(sum),
			open:    func() { s.openTask(v, id) },
			body:    func(c *ui.Context, pal *palette) { s.acpAskCard(c, pal, v, tk, a, ask) },
		})
	}
	return out
}
