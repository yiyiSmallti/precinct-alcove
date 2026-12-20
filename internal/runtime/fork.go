package runtime

import (
	"context"
	"errors"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// ErrForkUnsupported is a runtime without session/fork.
var ErrForkUnsupported = errors.New("执行者不支持分叉会话")

// ForkRequest asks a runtime for a new session that starts with the first
// KeepTurns turns (user prompts and what answered them) of SessionID's
// agent session, the rest left out. The old session is not touched.
//
// session/fork is an optional method of the runtime protocol. An adapter
// maps it onto its agent:
//   - Claude Agent SDK: query with resume set to the old agent session,
//     forkSession true and resumeSessionAt the last entry of turn
//     KeepTurns; the new session id comes in the system init message;
//   - Codex app-server: thread/fork with lastTurnId the id of turn
//     KeepTurns; the new thread is result.thread.id;
//   - Pi (rpc mode): fork at the entry of the first user message dropped;
//   - any other: answer method not found, and Alcove starts the new
//     session with the conversation written into its first message.
//
// Turns are counted as Alcove saw them: one per message the user sent.
type ForkRequest struct {
	SessionID    string `json:"sessionId"`
	NewSessionID string `json:"newSessionId"`
	KeepTurns    int    `json:"keepTurns"`
	DropTurns    int    `json:"dropTurns"`
}

// ForkSession runs session/fork. It returns the new agent session id, ""
// when the runtime does not tell it, and ErrForkUnsupported when the
// runtime has no session/fork.
func (p *Process) ForkSession(ctx context.Context, req ForkRequest) (string, error) {
	var res struct {
		AgentSessionID string `json:"agentSessionId"`
	}
	err := p.call(ctx, "session/fork", req, &res)
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr.Code == jsonrpc.CodeMethodNotFound {
		return "", ErrForkUnsupported
	}
	return res.AgentSessionID, err
}
