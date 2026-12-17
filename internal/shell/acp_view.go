package shell

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/acp"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func (s *Shell) acpComposer(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	a := ts.acp
	if tk.meta.HandedTo != "" {
		return
	}
	if ts.launching {
		ui.Text(c, "正在连接 Agent…").FontSize(12).TextColor(pal.subtle)
		if a != nil && smallButton(c, btnSecondary, "取消连接").Clicked() {
			s.closeACP(v, tk, true)
		}
		return
	}
	if a == nil {
		if !tk.meta.Terminal.Exited && smallButton(c, btnSecondary, "重试").Clicked() {
			s.launchTerminal(v, tk, tk.meta.Terminal.AgentSession != "", false, "")
		}
		return
	}
	if len(a.asks) > 0 {
		ask := a.asks[0]
		req := ask.req
		cardBox(c, pal, cardPlain).Padding(12).Gap(8).Children(func() {
			title := req.ToolCall.Title
			if title == "" {
				title = req.ToolCall.Kind
			}
			ui.Text(c, "请求权限 · "+title).FontSize(13).Bold()
			if len(req.ToolCall.RawInput) > 0 {
				codeBox(c, pal, string(req.ToolCall.RawInput), true)
			}
			for _, l := range req.ToolCall.Locations {
				ui.Text(c, l.Path).FontSize(12).Selectable()
			}
			answer := func(id, decision string) {
				if ask.ctx.Err() != nil || len(a.asks) == 0 || a.asks[0] != ask {
					return
				}
				a.asks = a.asks[1:]
				ask.answer <- id
				s.termDecide(v, tk, termsess.Decision{WorkspaceID: v.ws.ID, SessionID: tk.meta.Terminal.RepoSession, RequestID: req.ToolCall.ToolCallID, Tool: title, Input: req.ToolCall.RawInput, Device: s.localDevice(), AnsweredIn: "alcove", Outcome: decision})
			}
			ui.Row(c).Wrap().Gap(8).Children(func() {
				for _, o := range req.Options {
					label := map[string]string{"allow_once": "允许一次", "allow_always": "始终允许", "reject_once": "拒绝一次", "reject_always": "始终拒绝"}[o.Kind]
					if label == "" {
						continue
					}
					if o.Name != "" && o.Name != label {
						label += " · " + o.Name
					}
					if smallButton(c, btnSecondary, label).Key(o.OptionID).Clicked() {
						decision := "deny"
						if strings.HasPrefix(o.Kind, "allow_") {
							decision = "allow"
						}
						answer(o.OptionID, decision)
					}
				}
				if smallButton(c, btnGhost, "取消请求").Clicked() {
					answer("", "deny")
				}
			})
		})
	}
	s.pendingAttachments(c, pal, &tk.input)
	var stop func()
	if tk.session.Running() {
		stop = func() { s.terminalStop(tk) }
	}
	messageBox(c, pal, &tk.input, "task:"+tk.meta.ID, "发给 "+termsess.Title(tk.meta.Terminal.Program)+"…", 1, tk.session.Running() || a.switching, func(text string) {
		paths := composerAttach[&tk.input]
		delete(composerAttach, &tk.input)
		s.sendACP(v, tk, text, paths)
	}, stop, func(fit composerFit) {
		caps := a.session.Prompt
		if s.canAttach() && (caps.Image || caps.Audio || caps.EmbeddedContext) {
			if composerSquare(c, pal, icPlus, "添加附件").Clicked() {
				s.pickAttachments(&tk.input)
			}
		}
		for _, sel := range a.session.Selectors() {
			label := "模式"
			if sel.Kind == "model" {
				label = "模型"
			}
			chosen := sel.Current
			for _, item := range sel.Choices {
				if item.Key() == sel.Current {
					chosen = item.Label()
				}
			}
			if chosen != "" {
				label += " · " + chosen
			}
			b := smallButton(c, btnGhost, clip(label, 22)).Tooltip(label)
			if tk.session.Running() || a.switching {
				b.Disabled(true)
				continue
			}
			b.PopoverMenuButton(func(m *ui.Menu) {
				for _, item := range sel.Choices {
					if m.Item(item.Label()).Radio(item.Key() == sel.Current).Chosen() && item.Key() != sel.Current {
						s.selectACP(tk, sel, item.Key())
					}
				}
			})
		}
	}, nil, false, s.draftFiles(&tk.input))
}

func (s *Shell) selectACP(tk *taskView, sel acp.Selector, id string) {
	ts := tk.term
	a := ts.acp
	if a == nil || a.switching || tk.session.Running() {
		return
	}
	a.switching = true
	ts.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		u, err := a.client.Select(ctx, sel, id)
		s.post(func() {
			if ts.acp != a {
				return
			}
			a.switching = false
			if err != nil {
				ts.err = "切换失败：" + describe(err)
				return
			}
			a.session.Options.Apply(u)
		})
	}()
}
