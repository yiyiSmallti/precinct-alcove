package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Started with ALCOVE_FAKE_BRAIN, the test binary is the bots' brain: it
// refuses the first delivery of every card, finishes a card a moment after
// taking it, and never finishes one whose body is 卡住. The value is the
// file it logs to.
func init() {
	if path := os.Getenv("ALCOVE_FAKE_BRAIN"); path != "" {
		fakeBrain(path)
		os.Exit(0)
	}
}

func fakeBrain(path string) {
	logf, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(1)
	}
	lines := make(chan any, 64)
	go func() {
		for v := range lines {
			b, _ := json.Marshal(v)
			os.Stdout.Write(append(b, '\n'))
		}
	}()
	seen := map[string]int{}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	for n := 1; in.Scan(); n++ {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				CardID string
				Card   struct{ ID, Body, Lease string }
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil || m.Method == "" {
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"name": "@test/brain", "version": "1.0.0"}}
		c := m.Params.Card
		switch m.Method {
		case "onCardAssigned":
			if seen[c.ID]++; seen[c.ID] == 1 {
				fmt.Fprintln(logf, "refuse", c.ID)
				delete(reply, "result")
				reply["error"] = map[string]any{"code": -32000, "message": "busy"}
				break
			}
			fmt.Fprintln(logf, "start", c.ID)
			if !strings.Contains(c.Body, "卡住") {
				time.AfterFunc(300*time.Millisecond, func() {
					fmt.Fprintln(logf, "end", c.ID)
					lines <- map[string]any{"jsonrpc": "2.0", "id": "u" + c.ID, "method": "cards.update",
						"params": map[string]any{"id": c.ID, "lease": c.Lease, "state": board.Done}}
				})
			}
		case "onCardStopped":
			fmt.Fprintln(logf, "stop", m.Params.CardID)
		}
		lines <- reply
		if m.Method == "shutdown" {
			time.Sleep(50 * time.Millisecond)
			return
		}
	}
}

// The whole way with a real sidecar process: admission, refused delivery
// and retry, the lease's report, the limit, the time budget and 重试.
func TestCardsRunThroughTheScheduler(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, db := scheduledApp(t, t.TempDir())
	defer a.Close()
	if err := a.SetSchedulerLimits(sched.Limits{Global: 1}); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_FAKE_BRAIN="+logPath, "GORACE=atexit_sleep_ms=0")
	if err := a.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	var cards []board.Card
	for range 3 {
		cards = append(cards, testCard(t, a, bots.Budget{}))
	}
	wait := func(c board.Card, state string) board.Card {
		t.Helper()
		for end := time.Now().Add(60 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			got, err := a.homeCardGet(c.ID)
			if err == nil && got.State == state {
				return got
			}
			if time.Now().After(end) {
				b, _ := os.ReadFile(logPath)
				v, _ := db.Get(cardJob(got))
				t.Fatalf("%s is %s (%s), want %s\n%+v\n%s", c.ID, got.State, got.Note, state, v, b)
			}
		}
	}
	for _, c := range cards {
		got := wait(c, board.Done)
		v, _ := db.Get(cardJob(got))
		for end := time.Now().Add(10 * time.Second); v.State == sched.Running && time.Now().Before(end); v, _ = db.Get(cardJob(got)) {
			time.Sleep(time.Millisecond) // the card is stored just before its job settles
		}
		if v.State != sched.Succeeded || len(v.Runs) != 2 || v.Runs[0].Failure != sched.Transient {
			t.Fatal(v)
		}
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	// A limit of one: no card starts before the previous one ended.
	at, starts := 0, 0
	for _, line := range strings.Fields(string(b)) {
		switch line {
		case "start":
			at++
			starts++
		case "end":
			at--
		}
		if at > 1 {
			t.Fatal("two cards at once\n", string(b))
		}
	}
	if starts != 3 {
		t.Fatal(string(b))
	}

	// Out of time: the brain is told to stop and the owner decides.
	stuck := testCard(t, a, bots.Budget{WallTime: "1s"})
	if _, err = a.homeCardUpdate(stuck.ID, func(c *board.Card) error { c.Body = "卡住"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := wait(stuck, board.Waiting); !strings.Contains(got.Note, "时长上限") {
		t.Fatal(got.Note)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, _ = os.ReadFile(logPath); strings.Contains(string(b), "stop "+stuck.ID) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the brain was not stopped\n", string(b))
		}
	}
	if _, err = a.homeCardUpdate(stuck.ID, func(c *board.Card) error { c.Body = "这次能做完"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = a.EditPanelTask(t.Context(), BoardPlugin, stuck.ID, map[string]any{"action": "retry"}); err != nil {
		t.Fatal(err)
	}
	wait(stuck, board.Done)
	if _, err = a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: stuck.ID, Action: "retry"}); err == nil {
		t.Fatal("retried a finished card")
	}
}
