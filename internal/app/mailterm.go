package app

import (
	"context"
	"errors"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Text Alcove enters into a terminal by itself, with nobody pressing 发送.

type unattendedKey struct{}

// Unattended marks ctx for RemoteTerminalSend: the text must not go out
// together with what the user typed there and did not send.
func Unattended(ctx context.Context) context.Context {
	return context.WithValue(ctx, unattendedKey{}, true)
}

// IsUnattended reports whether a RemoteTerminalSend is Alcove's own.
func IsUnattended(ctx context.Context) bool { return ctx.Value(unattendedKey{}) != nil }

// ErrTerminalDraft refuses one while the user's text waits there.
var ErrTerminalDraft = errors.New("终端的输入框里有没发出的内容，等你发出或清空")

// TerminalStates are the terminal sessions by "<workspace>/<session>".
type TerminalStates map[string]mesh.TerminalSessionInfo

// Add notes a session's state.
func (t TerminalStates) Add(info mesh.TerminalSessionInfo) {
	t[info.WorkspaceID+"/"+info.SessionID] = info
}

// terminalStates asks whoever runs the terminals. In the window that takes
// its lock: code drawing the window uses MailIn instead.
func (a *App) terminalStates() TerminalStates {
	out := TerminalStates{}
	if a.Terminals != nil {
		for _, t := range a.Terminals.RemoteTerminalInfos() {
			out.Add(t)
		}
	}
	return out
}

// MailIn answers how mail and waits stand with the terminals as terms tells
// them. The window, which holds its own lock while it draws, passes what it
// sees itself: asking App.Terminals then would wait for that lock forever.
type MailIn struct {
	a     *App
	terms func() TerminalStates
}

func (a *App) MailIn(terms func() TerminalStates) MailIn { return MailIn{a, terms} }
