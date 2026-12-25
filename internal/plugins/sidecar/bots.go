package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// botsRequest serves the bots capability's requests (ADR 0012).
func botsRequest(ctx context.Context, svc BotService, plugin, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "bots.list":
		list, err := svc.List(ctx)
		if list == nil {
			list = []BotInfo{}
		}
		return map[string]any{"bots": list}, err
	case "bots.post":
		var q struct {
			Bot  string          `json:"bot"`
			Item json.RawMessage `json:"item"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Bot == "" || len(q.Item) == 0 {
			return nil, invalid(errors.New("bots.post needs bot and item"))
		}
		var it struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(q.Item, &it); err != nil || it.ID == "" {
			return nil, invalid(errors.New("bots.post: item needs an id"))
		}
		return map[string]any{}, svc.Post(ctx, plugin, q.Bot, q.Item)
	case "cards.create":
		var q struct {
			By   string    `json:"by"`
			Card CardInput `json:"card"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || (q.By != "index" && q.By != "org:index" && !strings.HasPrefix(q.By, "bot:")) {
			return nil, invalid(errors.New(`cards.create needs by ("index", "org:index" or "bot:<id>") and card`))
		}
		c, err := svc.CreateCard(ctx, plugin, q.By, q.Card)
		if err != nil {
			return nil, err
		}
		if q.Card.For != "" {
			return c, nil // { card, reused } already
		}
		return map[string]any{"card": c}, nil
	case "cards.update":
		var q CardUpdate
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return nil, invalid(errors.New("cards.update needs id"))
		}
		c, err := svc.UpdateCard(ctx, plugin, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"card": c}, nil
	case "cards.check":
		var q struct {
			ID      string `json:"id"`
			By      string `json:"by"`
			Verdict string `json:"verdict"`
			Note    string `json:"note,omitempty"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" || q.By == "" || q.Verdict == "" {
			return nil, invalid(errors.New("cards.check needs id, by and verdict"))
		}
		c, err := svc.CheckCard(ctx, plugin, q.ID, q.By, q.Verdict, q.Note)
		if err != nil {
			return nil, err
		}
		return map[string]any{"card": c}, nil
	case "cards.adopt":
		var q AdoptCardRequest
		if err := json.Unmarshal(raw, &q); err != nil || q.Key == "" ||
			(q.By != "index" && (!strings.HasPrefix(q.By, "bot:") || strings.TrimPrefix(q.By, "bot:") == "")) {
			return nil, invalid(errors.New(`cards.adopt needs by ("index" or "bot:<id>") and key`))
		}
		c, err := svc.AdoptCard(ctx, plugin, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"card": c}, nil
	case "bots.make":
		var q struct {
			Bot string `json:"bot"`
			Op  string `json:"op"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Bot == "" || q.Op == "" {
			return nil, invalid(errors.New("bots.make needs bot and op"))
		}
		return svc.Make(ctx, plugin, q.Bot, raw)
	case "cards.list":
		var q struct {
			Assignee string `json:"assignee"`
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &q)
		}
		cards, err := svc.ListCards(ctx, q.Assignee)
		return map[string]any{"cards": cards}, err
	case "rooms.get":
		var q struct {
			RoomID string `json:"roomId"`
			By     string `json:"by"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.RoomID == "" || q.By == "" {
			return nil, invalid(errors.New("rooms.get needs roomId and by"))
		}
		rs, ok := svc.(RoomService)
		if !ok {
			return nil, unavailable(method)
		}
		return rs.RoomGet(ctx, plugin, q.By, q.RoomID)
	case "rooms.milestone":
		var q RoomMilestoneRequest
		if err := json.Unmarshal(raw, &q); err != nil || q.RoomID == "" || q.By == "" || q.Action == "" {
			return nil, invalid(errors.New("rooms.milestone needs roomId, by and action"))
		}
		switch q.Action {
		case "add":
			if q.Title == "" {
				return nil, invalid(errors.New("rooms.milestone add needs title"))
			}
		case "rename":
			if q.MilestoneID == "" || q.Title == "" {
				return nil, invalid(errors.New("rooms.milestone rename needs milestoneId and title"))
			}
		case "waiting":
			if q.MilestoneID == "" {
				return nil, invalid(errors.New("rooms.milestone waiting needs milestoneId"))
			}
		default:
			return nil, invalid(errors.New("rooms.milestone action must be add, rename or waiting"))
		}
		rs, ok := svc.(RoomService)
		if !ok {
			return nil, unavailable(method)
		}
		return rs.RoomMilestone(ctx, plugin, q)
	}
	if handMethods[method] {
		var q struct {
			Bot    string `json:"bot"`
			CardID string `json:"cardId"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Bot == "" || q.CardID == "" {
			return nil, invalid(errors.New(method + " needs bot and cardId"))
		}
		return svc.Hands(ctx, plugin, method, raw)
	}
	return nil, unavailable(method)
}

// botsPlugin is the running sidecar holding bots: the bots' brain.
func (m *Manager) botsPlugin() *plugin {
	for _, p := range m.running("bots") {
		if p.conn() != nil {
			return p
		}
	}
	return nil
}

// BotCardAction forwards a click on a card in a bot's conversation to the
// bots' brain, which posted it; the host has checked the card is there.
func (m *Manager) BotCardAction(ctx context.Context, contributionID, action string, payload json.RawMessage) error {
	p := m.botsPlugin()
	if p == nil {
		return ErrNotRunning
	}
	c := p.conn()
	if c == nil {
		return ErrNotRunning
	}
	return c.Call(ctx, "onUiAction", map[string]any{"contributionId": contributionID, "action": action, "payload": payload}, nil)
}

// IsBotsBrain reports whether plugin is a running plugin holding bots.
func (m *Manager) IsBotsBrain(plugin string) bool {
	for _, p := range m.running("bots") {
		if p.name == plugin {
			return true
		}
	}
	return false
}

// HasBotsBrain reports whether a plugin holding bots is running.
func (m *Manager) HasBotsBrain() bool { return m.botsPlugin() != nil }

// BotsChanged pushes onBotsChanged with the full list to the bots' brain.
func (m *Manager) BotsChanged(list []BotInfo) {
	if list == nil {
		list = []BotInfo{}
	}
	for _, p := range m.running("bots") {
		if c := p.conn(); c != nil {
			p.enqueue(func() { c.Notify(context.Background(), "onBotsChanged", map[string]any{"bots": list}) })
		}
	}
}

// callBots calls the bots' brain; it answers once it stored what it got,
// and the host resends until then, so the brain treats a repeated id as
// handled.
func (m *Manager) callBots(ctx context.Context, method string, params any) error {
	p := m.botsPlugin()
	if p == nil {
		return ErrNotRunning
	}
	c := p.conn()
	if c == nil {
		return ErrNotRunning
	}
	return c.Call(ctx, method, params, nil)
}

// BotInput delivers the owner's message to a bot whose home is here.
func (m *Manager) BotInput(ctx context.Context, bot, id, text string, ts time.Time) error {
	return m.callBots(ctx, "onBotInput", map[string]any{"bot": bot, "id": id, "text": text, "ts": ts.UTC().Format(time.RFC3339Nano)})
}

// CardAssigned hands a queued card to its bot's brain.
func (m *Manager) CardAssigned(ctx context.Context, card any) error {
	return m.callBots(ctx, "onCardAssigned", map[string]any{"card": card})
}

// CardCheck hands a card entering acceptance to its checker's brain. A
// plugin from before this method answers method-not-found; the host ignores
// that and lets the check timeout ask the owner.
func (m *Manager) CardCheck(ctx context.Context, params any) error {
	return m.callBots(ctx, "onCardCheck", params)
}

// CardAnswer hands the owner's answer to a card's question to its brain.
func (m *Manager) CardAnswer(ctx context.Context, cardID, id, text string) error {
	return m.callBots(ctx, "onCardAnswer", map[string]any{"cardId": cardID, "id": id, "text": text})
}

// NotifyBots sends the bots' brain a notification it may ignore (where a
// card's hands opened or stopped).
func (m *Manager) NotifyBots(method string, params any) {
	for _, p := range m.running("bots") {
		if c := p.conn(); c != nil {
			p.enqueue(func() { c.Notify(context.Background(), method, params) })
		}
	}
}

// NotifyBotsSent sends a notification to the bots' brain now and reports
// whether a running brain's connection took it (a stopped or restarting
// brain did not): what is kept for the brain is dropped only then.
func (m *Manager) NotifyBotsSent(ctx context.Context, method string, params any) bool {
	sent := false
	for _, p := range m.running("bots") {
		if c := p.conn(); c != nil && c.Notify(ctx, method, params) == nil {
			sent = true
		}
	}
	return sent
}

// handMethods are the bots capability's requests about a card's hands
// (ADR 0012 design 4); BotService.Hands serves them.
var handMethods = map[string]bool{
	"devices.candidates": true, "sandbox.open": true, "sandbox.exec": true, "sandbox.read": true,
	"sandbox.write": true, "sandbox.list": true, "sandbox.close": true, "card.task.start": true,
}

// CardStopped tells the brain a card was taken from its bot or cancelled;
// bot is the assignee whose Ticket stops.
func (m *Manager) CardStopped(ctx context.Context, cardID, bot, reason string) error {
	return m.callBots(ctx, "onCardStopped", map[string]any{"cardId": cardID, "bot": bot, "reason": reason})
}
