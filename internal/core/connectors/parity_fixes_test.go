package connectors

import (
	"context"
	"strings"
	"testing"
)

func TestQuestionAskedAgainAfterAnsweredIsSentAgain(t *testing.T) {
	tasks := make(chan []string, 4)
	m := testManager(t, func(_ context.Context, turn Turn) (string, error) {
		if strings.HasPrefix(turn.Text, "t-") {
			turn.Follow(turn.Text)
		}
		tasks <- turn.Tasks()
		return "done", nil
	})
	l, f := testLink(t, m, Config{Owner: "42"})
	if code := l.receive(message{ID: "1", Sender: "42", Chat: "room", Text: "t-1"}); code != 202 {
		t.Fatal(code)
	}
	<-tasks
	await(t, f.sent)
	m.Report("t-1", "question:哪个分支？", "需要你回答：哪个分支？", false)
	if got := await(t, f.sent); !strings.Contains(got.Text, "哪个分支") {
		t.Fatalf("%+v", got)
	}
	m.Report("t-1", "question:哪个分支？", "需要你回答：哪个分支？", false)
	eventually(t, "the outbox empties", func() bool { l.mu.Lock(); defer l.mu.Unlock(); return len(l.st.Outbox) == 0 })
	// Answering clears the question on the card, and the report says nothing.
	m.Report("t-1", "", "", false)
	m.Report("t-1", "question:哪个分支？", "需要你回答：哪个分支？", false)
	if got := await(t, f.sent); !strings.Contains(got.Text, "哪个分支") {
		t.Fatalf("same question after answer was not sent: %+v", got)
	}
}
