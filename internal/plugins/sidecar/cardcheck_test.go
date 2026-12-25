package sidecar

import (
	"context"
	"encoding/json"
	"testing"
)

type stubBots struct {
	createdBy string
	created   CardInput
	checkedBy string
	check     [4]string
	adopted   AdoptCardRequest
}

func (s *stubBots) List(context.Context) ([]BotInfo, error) { return nil, nil }
func (s *stubBots) Post(context.Context, string, string, json.RawMessage) error {
	return nil
}
func (s *stubBots) CreateCard(_ context.Context, _ string, by string, c CardInput) (any, error) {
	s.createdBy, s.created = by, c
	return c, nil
}
func (s *stubBots) UpdateCard(context.Context, string, CardUpdate) (any, error) { return nil, nil }
func (s *stubBots) CheckCard(_ context.Context, _ string, id, by, verdict, note string) (any, error) {
	s.checkedBy = by
	s.check = [4]string{id, by, verdict, note}
	return map[string]any{"id": id}, nil
}
func (s *stubBots) AdoptCard(_ context.Context, _ string, req AdoptCardRequest) (any, error) {
	s.adopted = req
	return req, nil
}
func (s *stubBots) ListCards(context.Context, string) (any, error) { return nil, nil }
func (s *stubBots) Hands(context.Context, string, string, json.RawMessage) (any, error) {
	return nil, nil
}
func (s *stubBots) Make(context.Context, string, string, json.RawMessage) (any, error) {
	return nil, nil
}

// The plugin-facing check methods have the same bots capability as
// cards.update and pass the caller's identity through to the host.
func TestCardCheckSidecar(t *testing.T) {
	if methodCaps["cards.check"] != "bots" {
		t.Fatal("cards.check lacks the bots capability")
	}
	if _, ok := methodCaps["card.check"]; ok {
		t.Fatal("card.check alias still registered")
	}
	svc := &stubBots{}
	raw := json.RawMessage(`{"id":"c1","by":"bot:code","verdict":"return","note":"改一下"}`)
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.check", raw); err != nil {
		t.Fatal(err)
	}
	if svc.check != [4]string{"c1", "bot:code", "return", "改一下"} {
		t.Fatalf("%+v", svc.check)
	}
	for _, bad := range []string{`{"id":"c1","verdict":"pass"}`, `{"id":"c1","by":"","verdict":"pass"}`, `{"id":"c1","by":"index"}`} {
		svc := &stubBots{}
		if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.check", json.RawMessage(bad)); err == nil || svc.checkedBy != "" {
			t.Fatalf("accepted %s: %v", bad, err)
		}
	}
	if _, err := botsRequest(t.Context(), &stubBots{}, "@precinct/daily", "card.check", raw); err == nil {
		t.Fatal("card.check alias still served")
	}
	svc = &stubBots{}
	raw = json.RawMessage(`{"by":"index","card":{"title":"写","assignee":"code","doneMeans":"通过","userWords":"原话","needs":["a"]}}`)
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.create", raw); err != nil {
		t.Fatal(err)
	}
	if svc.createdBy != "index" || svc.created.DoneMeans != "通过" || svc.created.UserWords != "原话" || len(svc.created.Needs) != 1 || svc.created.Needs[0] != "a" {
		t.Fatalf("cards.create dropped new fields: %+v", svc.created)
	}
}
