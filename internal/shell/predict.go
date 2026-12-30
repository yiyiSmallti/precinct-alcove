package shell

import (
	"context"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// nextPrompt belongs to one conversation. Remember the completed turn even
// after dismissal, a failed request or NONE, so redrawing cannot ask again.
type nextPrompt struct {
	turn, answer, text string
	cancel             context.CancelFunc
}

func (s *Shell) canSuggest() bool {
	return s.App != nil && s.App.Creds != nil && !s.isRemote() && s.chatPrefs().SuggestPrompts
}

// Only completed messages reach the model. The draft and attachment paths
// never form part of the request. Superseded replies cannot replace a hint.
func (s *Shell) requestNext(dst *nextPrompt, turn, asked, answered string) *nextPrompt {
	if turn == "" || strings.TrimSpace(answered) == "" {
		return nil
	}
	if dst.turn == turn && dst.answer == answered {
		return dst
	}
	asked, _ = splitAttachments(agents.StripRebuild(asked))
	if strings.TrimSpace(asked) == "" {
		return nil
	}
	if dst.cancel != nil {
		dst.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	*dst = nextPrompt{turn: turn, answer: answered, cancel: cancel}
	go func() {
		defer cancel()
		text, err := s.App.NextPrompt(ctx, asked, answered)
		s.post(func() {
			if dst.turn != turn || dst.answer != answered {
				return
			}
			dst.cancel = nil
			if !s.canSuggest() {
				*dst = nextPrompt{}
				return
			}
			if err != nil {
				s.prefs.chatAskErr = describe(err)
				return
			}
			s.prefs.chatAskErr = ""
			dst.text = text
		})
	}()
	return dst
}

func (s *Shell) suggestionFor(tk *taskView, compact bool) *nextPrompt {
	if tk == nil || compact || !s.canSuggest() || tk.session.Running() || tk.starting ||
		tk.chat.next.text == "" || tk.chat.next.turn != lastTurnKey(tk.session.Entries) {
		return nil
	}
	return &tk.chat.next
}

func (s *Shell) botSuggestion(ct app.Contact, ch *botChat, compact bool) *nextPrompt {
	if compact || !s.canSuggest() || ch.input != "" || ch.sending || ct.Home != s.App.Identity.ID || ct.Source == bots.SourceOrg || strings.HasPrefix(ct.ID, "org:") ||
		ct.Status == "disabled" || s.liveDraft(ct) != nil || s.botTurnRunning(s.botTurnsOf(ct)) || len(s.asksOfBot(ct)) > 0 {
		return nil
	}
	msgs := ch.visit.visible(s.bots.convs[botPage(ct.Home, ct.ID)]).Messages
	if len(msgs) < 2 {
		return nil
	}
	last := msgs[len(msgs)-1]
	if last.From != "bot" || last.Kind == "card" || len(last.Card) != 0 || strings.HasPrefix(last.ID, "task-") {
		return nil
	}
	for i := len(msgs) - 2; i >= 0; i-- {
		if msgs[i].From == "me" {
			return s.requestNext(&ch.next, msgs[i].ID, msgs[i].Text, last.Text)
		}
	}
	return nil
}

func (s *Shell) inboxSuggestion(name string, ch *chat) *nextPrompt {
	if !s.canSuggest() || !s.inboxHers(name) || ch.input != "" || len(ch.attached) > 0 || len(ch.entries)-ch.visit.start() < 2 || s.inboxStepping(name) || len(s.asksOf(name)) > 0 {
		return nil
	}
	last := ch.entries[len(ch.entries)-1].item
	if last == nil || last.Kind != "message" || last.Issue != nil || strings.HasPrefix(last.ID, "task-") {
		return nil
	}
	for i := len(ch.entries) - 2; i >= ch.visit.start(); i-- {
		e := ch.entries[i]
		if e.item != nil && e.item.Issue != nil {
			return nil
		}
		if e.out != nil {
			if e.out.state != outDelivered || last.ReplyTo != "" && last.ReplyTo != e.out.id {
				return nil
			}
			return s.requestNext(&ch.next, e.out.id, e.out.text, last.Text)
		}
	}
	return nil
}

func (s *Shell) terminalSuggestion(v *wsView, tk *taskView) *nextPrompt {
	if !s.canSuggest() || tk.input != "" || tk.session.Running() || tk.starting || tk.botTurn || tk.meta.Source != "" ||
		v.ws.OwnerName() != workspace.Personal || s.hiddenWS[v.ws.ID] || tk.term.needsTerminal ||
		tk.term.conv != nil && tk.term.conv.Running || endedShort(tk.session) != nil {
		return nil
	}
	es := tk.session.Entries
	if len(es) < 2 {
		return nil
	}
	last := es[len(es)-1]
	if last.Kind != events.Assistant || last.Streaming {
		return nil
	}
	for i := len(es) - 2; i >= 0; i-- {
		e := es[i]
		if e.Kind != events.User {
			continue
		}
		if e.From != "" || e.WorkRound > 1 || planConfirm(e) {
			return nil
		}
		text := e.Text
		if tk.isACP() {
			text, _, _ = strings.Cut(text, "\n附件 · ")
		}
		return s.requestNext(&tk.chat.next, e.Key, text, last.Text)
	}
	return nil
}
