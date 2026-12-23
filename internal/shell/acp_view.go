package shell

import (
	"context"
	"fmt"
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
		ui.Text(c, tx("正在连接 Agent…")).FontSize(12).TextColor(pal.subtle)
		if a != nil && smallButton(c, btnSecondary, tx("取消连接")).Clicked() {
			s.closeACP(v, tk, true)
		}
		return
	}
	if a == nil {
		if !tk.meta.Terminal.Exited && smallButton(c, btnSecondary, tx("重试")).Clicked() {
			s.launchTerminal(v, tk, tk.meta.Terminal.AgentSession != "", false, "")
		}
		if canRetryInTerminal(tk) && smallButton(c, btnSecondary, tx("改用终端")).Clicked() {
			s.retryInTerminal(v, tk)
		}
		return
	}
	if len(a.asks) > 0 {
		s.acpAskCard(c, pal, v, tk, a, a.asks[0])
	}
	tk.chat.reader.quoteBar(c, pal, &tk.input)
	s.pendingAttachments(c, pal, &tk.input)
	var stop func()
	if tk.session.Running() {
		stop = func() { s.terminalStop(tk) }
	}
	messageBox(c, pal, &tk.input, "task:"+tk.meta.ID, fmt.Sprintf(tx("发给 %s…"), termsess.Title(tk.meta.Terminal.Program)), 1, tk.session.Running() || a.switching, func(text string) {
		paths := composerAttach[&tk.input]
		delete(composerAttach, &tk.input)
		s.sendACP(v, tk, text, paths)
	}, stop, func(fit composerFit) {
		caps := a.session.Prompt
		if s.canAttach() && (caps.Image || caps.Audio || caps.EmbeddedContext) {
			if composerSquare(c, pal, icPlus, tx("添加附件")).Clicked() {
				s.pickAttachments(&tk.input)
			}
		}
		for _, sel := range a.session.Selectors() {
			label := tx("模式")
			if sel.Kind == "model" {
				label = tx("模型")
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
	}, nil, false, s.draftFiles(&tk.input), s.taskEditor(v, tk), func() []string { return userWords(tk) })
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
				ts.err = tx("切换失败：") + describe(err)
				return
			}
			a.session.Options.Apply(u)
		})
	}()
}
