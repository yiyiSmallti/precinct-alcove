package app

import (
	"testing"
	"time"
)

// TestCloseWaitsForTheBots: a round of the bots' pump under way when Alcove
// closes ends before Close returns, so nothing writes the data folder after.
func TestCloseWaitsForTheBots(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-", BotRetry: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Hold a round where it starts, and let it go while Close waits.
	a.bots.pumping.Lock()
	time.Sleep(50 * time.Millisecond)
	closed := make(chan struct{})
	go func() {
		a.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Error("Close returned with a round under way")
	case <-time.After(500 * time.Millisecond):
	}
	a.bots.pumping.Unlock()
	select {
	case <-closed:
	case <-time.After(botsCloseWait):
		t.Fatal("Close did not return once the round ended")
	}
	select {
	case <-a.botsDone:
	default:
		t.Error("the pump still runs")
	}
}
