package sidecar

import (
	"context"
	"encoding/json"
	"testing"
)

type handOnServices struct{ BotService }

func (handOnServices) CreateCard(_ context.Context, _, _ string, in CardInput) (any, error) {
	card := map[string]any{"id": "card-1"}
	if in.For != "" {
		return map[string]any{"card": card, "reused": true}, nil
	}
	return card, nil
}

// cards.create answers { card } whether or not the card is handed on (for);
// handed on, reused stands beside it, not inside.
func TestCardsCreateAnswerShape(t *testing.T) {
	for raw, want := range map[string]string{
		`{"by":"bot:x","card":{"title":"画图","assignee":"y"}}`:                              `{"card":{"id":"card-1"}}`,
		`{"by":"bot:x","card":{"title":"画图","assignee":"y","for":"card-0","blocks":true}}`: `{"card":{"id":"card-1"},"reused":true}`,
	} {
		out, err := botsRequest(context.Background(), handOnServices{}, "p", "cards.create", json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(out); string(got) != want {
			t.Errorf("%s\n got %s\nwant %s", raw, got, want)
		}
	}
}
