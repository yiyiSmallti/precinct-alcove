package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// acpOrTerminal is how an ACP session of program starts with the command
// installed: inv itself, or, when that command is too old to serve ACP, the
// terminal (note says why). A conversation already held over ACP waits for
// the update instead: the terminal could not go on with it.
func (s *Shell) acpOrTerminal(ctx context.Context, program string, inv agents.Invocation, resume bool) (_ agents.Invocation, note string, err error) {
	has, need := inv.TooOld(ctx, program)
	if need == "" {
		return inv, "", nil
	}
	old := fmt.Sprintf(tx("%s 是 %s，原生对话需要 %s 或更新的版本"), termsess.Title(program), has, need)
	if resume {
		return inv, "", errors.New(old + tx("。更新后再点「继续」"))
	}
	inv, err = s.App.AgentSettings().Resolve(ctx, program, false)
	return inv, old + tx("，所以这个会话用终端。更新后，新会话会用原生对话。"), err
}

// acpToTerminal makes an ACP session that never got to talk a terminal one,
// and returns its first message for there: files the conversation would have
// sent along are named by their paths.
func (s *Shell) acpToTerminal(v *wsView, tk *taskView, first string) string {
	view := viewTerminal
	if termsess.Rich(tk.meta.Terminal.Program) {
		view = viewConversation
	}
	tk.meta.Terminal.View = view
	if paths := composerAttach[&tk.input]; len(paths) > 0 {
		first = strings.TrimSpace(first + "\n\n附件：\n" + strings.Join(paths, "\n"))
		delete(composerAttach, &tk.input)
	}
	s.saveTask(v, tk)
	return first
}

// fallbackNote says over the terminal why it is there.
func (ts *termState) fallbackNote(program, note string) {
	switch {
	case note == "":
	case termsess.Rich(program):
		if ts.err == "" {
			ts.err = note
		}
	default:
		ts.unreadable = note
	}
}

// retryInTerminal starts in the terminal a session whose ACP connection
// failed before anything was said.
func (s *Shell) retryInTerminal(v *wsView, tk *taskView) {
	first := s.acpToTerminal(v, tk, tk.input)
	setDraft(&tk.input, "")
	tk.meta.Terminal.Exited = false
	s.launchTerminal(v, tk, false, false, first)
}

// canRetryInTerminal reports whether retryInTerminal is there to offer.
func canRetryInTerminal(tk *taskView) bool {
	ts := tk.term
	return tk.isACP() && ts != nil && ts.acp == nil && !ts.launching && ts.err != "" &&
		tk.meta.Terminal.AgentSession == "" && tk.meta.HandedTo == "" && len(ts.conv.Entries) == 0
}
