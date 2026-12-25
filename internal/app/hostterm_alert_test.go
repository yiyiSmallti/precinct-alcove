package app

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func hostTermForAlertTest(a *App, program string) (*HostTerminals, *hostTerm) {
	h := &HostTerminals{a: a, sessions: map[string]*hostTerm{}}
	t := &hostTerm{
		ws: "ws-1", id: "term-1", program: program, status: "running",
		conv: termsess.NewConversation(program),
	}
	t.ledger.closed = true // no ledger writes in this unit test
	h.sessions[t.id] = t
	return h, t
}

func TestHostTerminalHooksBroadcastAlerts(t *testing.T) {
	a := &App{}
	var got []mesh.TaskAlert
	a.SetTaskAlertHandler(func(al mesh.TaskAlert) { got = append(got, al) })
	h, term := hostTermForAlertTest(a, termsess.Claude)

	h.hook(term, &termsess.Hook{Event: "Stop"})
	h.hook(term, &termsess.Hook{Event: "Notification", Payload: json.RawMessage(`{"notification_type":"idle_prompt","message":"idle"}`)})
	if len(got) != 1 || got[0].Kind != mesh.AlertDone || got[0].Session != "term-1" || got[0].Workspace != "ws-1" {
		t.Fatalf("Stop alert = %+v", got)
	}

	h.hook(term, &termsess.Hook{Event: "PreToolUse", Payload: json.RawMessage(`{"tool_name":"ExitPlanMode"}`)})
	if len(got) != 2 || got[1].Kind != mesh.AlertQuestion || got[1].Session != "term-1" {
		t.Fatalf("ExitPlanMode alert = %+v", got)
	}

	h.hook(term, &termsess.Hook{Event: "Notification", Payload: json.RawMessage(`{"notification_type":"permission_prompt","message":"需要权限"}`)})
	h.hook(term, &termsess.Hook{Event: "Notification", Payload: json.RawMessage(`{"notification_type":"permission_prompt","message":"需要权限"}`)})
	if len(got) != 3 || got[2].Kind != mesh.AlertQuestion || got[2].Session != "term-1" {
		t.Fatalf("Notification alerts = %+v", got)
	}
}

func TestHostTerminalReportsBroadcastAlerts(t *testing.T) {
	a := &App{}
	var got []mesh.TaskAlert
	a.SetTaskAlertHandler(func(al mesh.TaskAlert) { got = append(got, al) })
	h, term := hostTermForAlertTest(a, termsess.Codex)

	term.status = "idle"
	h.report(term, progstatus.Report{State: progstatus.Blocked, Message: "需要确认"})
	h.report(term, progstatus.Report{State: progstatus.Blocked, Message: "需要确认"})
	if len(got) != 1 || got[0].Kind != mesh.AlertQuestion || got[0].Session != "term-1" {
		t.Fatalf("Blocked alerts = %+v", got)
	}
	term.status = "running"
	h.report(term, progstatus.Report{State: progstatus.Idle})
	if len(got) != 2 || got[1].Kind != mesh.AlertDone || got[1].Session != "term-1" {
		t.Fatalf("turn end alerts = %+v", got)
	}
}
