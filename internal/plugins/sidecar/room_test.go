package sidecar

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type roomStub struct {
	stubBots
	getBy, getID string
	milestone    RoomMilestoneRequest
}

func (s *roomStub) RoomGet(_ context.Context, _ string, by, id string) (any, error) {
	s.getBy, s.getID = by, id
	return map[string]any{"room": map[string]any{"id": id}}, nil
}
func (s *roomStub) RoomMilestone(_ context.Context, _ string, q RoomMilestoneRequest) (any, error) {
	s.milestone = q
	return map[string]any{"ok": true}, nil
}

func TestRoomSidecarMethods(t *testing.T) {
	if methodCaps["rooms.get"] != "bots" || methodCaps["rooms.milestone"] != "bots" {
		t.Fatal("rooms methods lack the bots capability")
	}
	svc := &roomStub{}
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "rooms.get", json.RawMessage(`{"roomId":"r1","by":"bot:code"}`)); err != nil {
		t.Fatal(err)
	}
	if svc.getBy != "bot:code" || svc.getID != "r1" {
		t.Fatalf("rooms.get parsed %q %q", svc.getBy, svc.getID)
	}
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "rooms.milestone", json.RawMessage(`{"roomId":"r1","milestoneId":"m1","by":"index","action":"waiting"}`)); err != nil {
		t.Fatal(err)
	}
	if svc.milestone.RoomID != "r1" || svc.milestone.MilestoneID != "m1" || svc.milestone.By != "index" || svc.milestone.Action != "waiting" {
		t.Fatalf("rooms.milestone parsed %+v", svc.milestone)
	}
	for _, bad := range []string{`{"roomId":"r1"}`, `{"by":"index"}`, `{"roomId":"r1","by":""}`, `{"room":"r1","by":"index"}`} {
		if _, err := botsRequest(t.Context(), &roomStub{}, "@precinct/daily", "rooms.get", json.RawMessage(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, bad := range []string{
		`{"roomId":"r1","by":"index","action":"done","milestoneId":"m1"}`,
		`{"roomId":"r1","by":"index","action":"update","milestoneId":"m1","title":"x"}`,
		`{"roomId":"r1","by":"index","action":"add"}`,
		`{"roomId":"r1","by":"index","action":"rename","title":"x"}`,
		`{"roomId":"r1","by":"index","action":"waiting"}`,
	} {
		if _, err := botsRequest(t.Context(), &roomStub{}, "@precinct/daily", "rooms.milestone", json.RawMessage(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, err := botsRequest(t.Context(), &stubBots{}, "@precinct/daily", "rooms.get", json.RawMessage(`{"roomId":"r1","by":"index"}`)); err == nil {
		t.Fatal("rooms.get served without room support")
	}
	create := &roomStub{}
	if _, err := botsRequest(t.Context(), create, "@precinct/daily", "cards.create", json.RawMessage(`{"by":"index","card":{"title":"写","assignee":"code","room":"r1"}}`)); err != nil {
		t.Fatal(err)
	}
	if create.created.Room != "r1" {
		t.Fatalf("cards.create dropped room: %+v", create.created)
	}
}

// cards.create carries for and blocks (a bot handing work on in its group)
// to the host as they are.
func TestHandoffFieldsThroughSidecar(t *testing.T) {
	svc := &stubBots{}
	raw := json.RawMessage(`{"by":"bot:code","card":{"title":"画图","assignee":"artist","for":"card-a","blocks":true}}`)
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.create", raw); err != nil {
		t.Fatal(err)
	}
	if svc.createdBy != "bot:code" || svc.created.For != "card-a" || !svc.created.Blocks {
		t.Fatalf("cards.create dropped for/blocks: %+v", svc.created)
	}
	// Without them nothing is sent: an older host sees the same request as before.
	svc = &stubBots{}
	if _, err := botsRequest(t.Context(), svc, "@precinct/daily", "cards.create", json.RawMessage(`{"by":"index","card":{"title":"写","assignee":"code"}}`)); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(svc.created)
	if svc.created.For != "" || svc.created.Blocks || strings.Contains(string(b), `"for"`) || strings.Contains(string(b), `"blocks"`) {
		t.Fatalf("empty for/blocks marshalled: %s", b)
	}
}

// What a brain is told of the groups a bot is in: the members it may hand
// work to, with omitempty on the way out.
func TestRoomPeersJSON(t *testing.T) {
	b, err := json.Marshal(BotInfo{ID: "code", Name: "编码", Source: "first-party", Home: "h", Dir: "/d", Persona: "p",
		Rooms: []RoomPeers{{RoomID: "r1", Name: "游戏组", Goal: "做出第一关", Members: []string{"code", "artist", "index"}, Peers: []string{"artist"}, HasIndex: true}}})
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Rooms []map[string]any `json:"rooms"`
	}
	if err := json.Unmarshal(b, &v); err != nil || len(v.Rooms) != 1 {
		t.Fatalf("%s %v", b, err)
	}
	r := v.Rooms[0]
	if r["roomId"] != "r1" || r["goal"] != "做出第一关" || r["hasIndex"] != true || r["paused"] != nil {
		t.Fatalf("room peers: %v", r)
	}
	if peers, ok := r["peers"].([]any); !ok || len(peers) != 1 || peers[0] != "artist" {
		t.Fatalf("peers: %v", r["peers"])
	}
	b, _ = json.Marshal(BotInfo{ID: "code", Name: "编码", Source: "first-party", Home: "h", Dir: "/d", Persona: "p"})
	if strings.Contains(string(b), `"rooms"`) {
		t.Fatalf("no group still sent rooms: %s", b)
	}
}
