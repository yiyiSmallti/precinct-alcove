package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// The runtimes a bot's owner lets it hand work to (hands.executors, the
// panel's 可交给) reach its brain; a bot without any says nothing.
func TestBotInfoCarriesExecutors(t *testing.T) {
	var b bots.Bot
	b.ID = "claude"
	b.Hands.Executors = []string{"claude-code"}
	raw, _ := json.Marshal(botInfo(b))
	if !strings.Contains(string(raw), `"executors":["claude-code"]`) {
		t.Fatalf("executors missing: %s", raw)
	}
	b.Hands.Executors = nil
	raw, _ = json.Marshal(botInfo(b))
	if strings.Contains(string(raw), `"executors"`) {
		t.Fatalf("an empty list should be left out: %s", raw)
	}
}
