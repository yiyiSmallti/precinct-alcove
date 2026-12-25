package bots

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRoomLegacyJSONAndNewFields(t *testing.T) {
	old := `[{"ID":"old","Name":"旧群","Members":[{"ID":"a","Name":"甲"},{"ID":"b","Name":"乙"}],"Posts":[{"Sender":"我","Text":"早","At":"2025-01-02T03:04:05Z"}],"All":false}]`
	var rooms []Room
	if err := json.Unmarshal([]byte(old), &rooms); err != nil || len(rooms) != 1 {
		t.Fatal(err, rooms)
	}
	r := rooms[0]
	if r.ID != "old" || r.Name != "旧群" || len(r.Members) != 2 || len(r.Posts) != 1 {
		t.Fatal(r)
	}
	if r.Goal != "" || r.Rules != "" || r.RulesRev != 0 || r.WorkspaceID != "" || r.Paused || r.PauseReason != "" || len(r.Milestones) != 0 || r.Limits != (RoomLimits{}) {
		t.Fatalf("legacy room got new state: %+v", r)
	}
	if active, tokens := r.EffectiveLimits(); active != DefaultRoomActiveCards || tokens != DefaultRoomTokens {
		t.Fatalf("defaults %d/%d", active, tokens)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"goal", "rules", "rulesRev", "workspaceId", "pendingProjectDir", "paused", "pauseReason", "limits", "milestones"} {
		if strings.Contains(string(out), `"`+key+`"`) {
			t.Fatalf("empty %s was written: %s", key, out)
		}
	}
	full := Room{ID: "r", Name: "项目组", Goal: "发布", Rules: "先测试", RulesRev: 2, WorkspaceID: "w",
		PausedByOwner: true, OwnerPauseReason: "等确认", Limits: RoomLimits{ActiveCards: 3, Tokens: 99},
		Milestones: []Milestone{{ID: "m", Title: "初稿", State: MilestoneWaiting, At: time.Unix(1, 0).UTC()}}}
	full.SyncPause()
	b, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var back Room
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Goal != full.Goal || back.Rules != full.Rules || back.RulesRev != full.RulesRev || back.WorkspaceID != full.WorkspaceID || !back.Paused || back.PauseReason != full.PauseReason || back.Limits != full.Limits || len(back.Milestones) != 1 || back.Milestones[0].State != MilestoneWaiting {
		t.Fatalf("roundtrip %+v\n%s", back, b)
	}
	if !back.HasMember("r") && back.HasMember("b") {
		t.Fatal("membership")
	}
}
