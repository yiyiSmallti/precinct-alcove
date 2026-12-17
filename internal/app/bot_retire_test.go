package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// A bot that takes a deleted one's ID gets none of its work: not the cards
// still queued, not its schedules' missed times, not what another device
// sent before the deletion.
func TestRemovedBotWorkStaysBehind(t *testing.T) {
	now := time.Date(2026, 5, 4, 8, 0, 0, 0, time.UTC)
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-", Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	def := bots.Def{ID: "helper", Name: "原助手", Source: bots.SourceSelf, Triggers: []bots.Trigger{{Kind: "schedule", Cron: "0 9 * * *", TZ: "UTC", Card: "早报", Prompt: "写早报"}}}
	if _, err := a.PutBot(def, ""); err != nil {
		t.Fatal(err)
	}
	a.fireSchedules(t.Context()) // counts from here
	queued, err := a.createCard(t.Context(), CardInput{Title: "旧指令", Assignee: "helper"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []board.Card{
		{ID: "finished", Title: "x", Assignee: "helper", Home: a.Identity.ID, State: board.Done},
		{ID: "elsewhere", Title: "x", Assignee: "helper", Home: "another", State: board.Queued, Pending: true},
		{ID: "other", Title: "x", Assignee: "code", Home: a.Identity.ID, State: board.Queued},
	} {
		if _, err := a.Board.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	sent := now
	now = now.Add(time.Minute)
	if err := a.RemoveBot("helper", true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(26 * time.Hour) // past the old bot's next time
	if _, err := a.PutBot(def, ""); err != nil {
		t.Fatal(err)
	}
	a.fireSchedules(t.Context())
	cards, err := a.Board.List()
	if err != nil || len(cards) != 4 {
		t.Fatalf("new bot ran the old one's schedule: %+v %v", cards, err)
	}
	want := map[string]string{queued.ID: board.Cancelled, "finished": board.Done, "elsewhere": board.Queued, "other": board.Queued}
	for _, c := range cards {
		if c.State != want[c.ID] {
			t.Errorf("card %s is %s", c.ID, c.State)
		}
		if a.cardStillDue(c) != (c.State == board.Queued) {
			t.Errorf("card %s: still due", c.ID)
		}
	}
	if a.cardStillDue(queued) {
		t.Error("a copy from before the deletion is still delivered")
	}

	// Another device's outbox.
	if _, err := a.remoteBotSend(t.Context(), "peer", mesh.BotSendRequest{BotID: "helper", ID: "old", Text: "旧指令", TS: sent}); err == nil {
		t.Error("took a message for the deleted bot")
	}
	if _, err := a.remoteCardCreate(t.Context(), "peer", mesh.CardCreateRequest{ID: "old", Title: "旧卡", Assignee: "helper", At: sent}); err == nil {
		t.Error("took a card for the deleted bot")
	}
	if conv, err := a.BotConversation("", "helper"); err != nil || len(conv.Messages) != 0 {
		t.Fatalf("conversation %+v %v", conv, err)
	}
	if _, err := a.remoteBotSend(t.Context(), "peer", mesh.BotSendRequest{BotID: "helper", ID: "new", Text: "新指令", TS: now}); err != nil {
		t.Error("message for the new bot:", err)
	}
	if _, err := a.remoteCardCreate(t.Context(), "peer", mesh.CardCreateRequest{ID: "new", Title: "新卡", Assignee: "helper", At: now}); err != nil {
		t.Error("card for the new bot:", err)
	}
}

func TestRetireBotWorkUndo(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.PutBot(bots.Def{ID: "helper", Name: "助手", Source: bots.SourceSelf}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Put(board.Card{ID: "c", Title: "x", Assignee: "helper", Home: a.Identity.ID, State: board.Waiting, Question: "哪个？"}); err != nil {
		t.Fatal(err)
	}
	fired := time.Now().UTC()
	a.bots.mu.Lock()
	a.bots.fired["helper#0#x#"] = fired
	a.bots.mu.Unlock()
	// Settings that cannot be read stop the deletion halfway.
	if err := os.WriteFile(a.Layout.Settings(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveBot("helper", false); err == nil {
		t.Fatal("deleted with unreadable settings")
	}
	if c, err := a.Board.Get("c"); err != nil || c.State != board.Waiting || c.Question != "哪个？" {
		t.Errorf("card not put back: %+v %v", c, err)
	}
	a.bots.mu.Lock()
	got := a.bots.fired["helper#0#x#"]
	a.bots.mu.Unlock()
	if !got.Equal(fired) {
		t.Error("schedule clock not put back")
	}
	if err := a.beforeBotRemoval("helper", fired.Add(-time.Hour)); err != nil {
		t.Error("still counts as deleted:", err)
	}
	// Without a readable record nothing from another device gets through.
	if err := os.WriteFile(filepath.Join(a.contactsDir(), "removed.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.beforeBotRemoval("helper", fired); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Error("unreadable record ignored:", err)
	}
}

func TestRemoveBotWaitsForInFlightDelivery(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.PutBot(bots.Def{ID: "helper", Name: "助手", Source: bots.SourceSelf}, ""); err != nil {
		t.Fatal(err)
	}
	release := a.useBot("helper")
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- a.RemoveBot("helper", false)
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("RemoveBot returned while delivery held the bot: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RemoveBot did not finish after delivery ended")
	}
	if _, err := a.Bots.Get("helper"); err == nil {
		t.Fatal("bot not removed")
	}
}

// A patrol reads and writes in the bot's folder after it let go of the
// bot's lock: deleting waits until it is over.
func TestRemoveBotDuringPatrol(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.PutBot(bots.Def{ID: "helper", Name: "助手", Source: bots.SourceSelf}, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.SavePatrol("helper", Patrol{On: true}); err != nil {
		t.Fatal(err)
	}
	_, err = a.patrolNow(t.Context(), "helper", func(context.Context, bots.Bot, string, string) (string, error) {
		if err := a.RemoveBot("helper", false); err == nil {
			t.Error("deleted while patrolling")
		}
		return `{"suggestions":[]}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveBot("helper", false); err != nil {
		t.Fatal(err)
	}
}
