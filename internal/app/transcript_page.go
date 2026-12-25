package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// remoteTranscript answers remote.transcript.get, with the part asked for.
func (a *App) remoteTranscript(req mesh.TranscriptRequest) any {
	out, running := a.wholeTranscript(req)
	paged := pageTranscript(out, req, running)
	if running {
		return HostTranscript{TranscriptResponse: paged, Running: true}
	}
	return paged
}

// wholeTranscript is a task's conversation; running is told of a host's own
// view only (HostTranscript).
func (a *App) wholeTranscript(req mesh.TranscriptRequest) (out mesh.TranscriptResponse, running bool) {
	if saved, ok := a.Tasks.Get(req.WorkspaceID, req.TaskID); ok && saved.IsTerminal() {
		if a.Terminals != nil {
			if snap, found := a.Terminals.RemoteTerminalSnapshot(req.WorkspaceID, req.TaskID); found {
				return mesh.TranscriptResponse{Snapshot: snap, Found: true}, false
			}
		}
		snap, found := a.LoadTerminalConversation(req.TaskID)
		return mesh.TranscriptResponse{Snapshot: snap, Found: found}, false
	}
	if req.Live {
		return a.liveTranscript(req.WorkspaceID, req.TaskID), false
	}
	if live, ok := a.hostHistory.transcript(req.WorkspaceID, req.TaskID); ok {
		return live.TranscriptResponse, live.Running
	}
	var snap events.Snapshot
	if err := a.Tasks.LoadTranscript(req.WorkspaceID, req.TaskID, &snap); err != nil {
		return mesh.TranscriptResponse{}, false
	}
	return mesh.TranscriptResponse{Snapshot: snap, Found: true}, false
}

// pageTranscript cuts out down to the entries req asks for and leaves the
// content away when the caller has it. A request that names neither gets out
// as it is.
func pageTranscript(out mesh.TranscriptResponse, req mesh.TranscriptRequest, running bool) mesh.TranscriptResponse {
	if req.Limit <= 0 && req.Etag == "" {
		return out
	}
	if req.Limit > 0 {
		total := out.Snapshot.Len()
		end := total
		if req.Before > 0 {
			end = min(req.Before, total)
		}
		start := max(end-req.Limit, 0)
		out.Snapshot = out.Snapshot.Page(start, end)
		out.Paged, out.Start, out.Total = true, &start, &total
	}
	// Through numbers the events of every task, so it moves without a change
	// here; it is told either way.
	through := out.Through
	out.Through = 0
	b, err := json.Marshal(HostTranscript{TranscriptResponse: out, Running: running})
	out.Through = through
	if err != nil {
		return out
	}
	sum := sha256.Sum256(b)
	out.Etag = hex.EncodeToString(sum[:16])
	if out.Etag == req.Etag {
		out.Unchanged, out.Snapshot = true, events.Snapshot{Entries: []events.Entry{}}
	}
	return out
}
