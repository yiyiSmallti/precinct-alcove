package sidecar

import (
	"encoding/json"
	"testing"
)

func TestCardAdoptSidecar(t *testing.T) {
	if methodCaps["cards.adopt"] != "bots" {
		t.Fatal("cards.adopt lacks the bots capability")
	}
	svc := &stubBots{}
	raw := json.RawMessage(`{"by":"bot:code","key":"ticket-1","title":"写脚本","body":"正文","doneMeans":"有测试","userWords":"原话","workspaceId":"ws","executor":"index"}`)
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.adopt", raw); err != nil {
		t.Fatal(err)
	}
	if svc.adopted.By != "bot:code" || svc.adopted.Key != "ticket-1" || svc.adopted.Title != "写脚本" ||
		svc.adopted.DoneMeans != "有测试" || svc.adopted.UserWords != "原话" || svc.adopted.WorkspaceID != "ws" || svc.adopted.Executor != "index" {
		t.Fatalf("cards.adopt dropped fields: %+v", svc.adopted)
	}
	for _, bad := range []string{
		`{"by":"index","title":"无 key"}`,
		`{"by":"me","key":"k","title":"身份"}`,
		`{"by":"org:index","key":"k","title":"组织"}`,
		`{"by":"bot:","key":"k","title":"空 bot"}`,
	} {
		svc := &stubBots{}
		if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.adopt", json.RawMessage(bad)); err == nil || svc.adopted.Key != "" {
			t.Fatalf("accepted %s: %v", bad, err)
		}
	}
}
