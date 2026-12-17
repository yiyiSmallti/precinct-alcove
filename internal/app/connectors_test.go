package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestConnectorReviewGoesToTheChat(t *testing.T) {
	a := &App{}
	key := reviewKey{"rt", "sid"}
	var asked []connectors.Prompt
	reply := connectors.Reply{Allowed: true, Selected: []int{1}, Text: "2"}
	var failed error
	turn := connectors.Turn{Ask: func(_ context.Context, p connectors.Prompt) (connectors.Reply, error) {
		asked = append(asked, p)
		return reply, failed
	}}
	review := func(ap *alrt.ApprovalRequest, q *alrt.QuestionRequest) alrt.ReviewResult {
		a.ChatLinks.active.Store(key, turn)
		return a.connectorReview(t.Context(), "rt", "sid", ap, q)
	}
	ap := &alrt.ApprovalRequest{ToolName: "bash", Reason: "Run command: pwd"}
	if r := review(ap, nil); r.Outcome != alrt.Rejected || r.By == "" || len(asked) != 0 {
		t.Fatalf("a member's turn reached an approval: %+v", r)
	}
	turn.Owner = true
	if r := review(ap, nil); r.Outcome != alrt.AllowedOnce || !asked[0].Approval || asked[0].Text != ap.Reason {
		t.Fatalf("%+v %+v", r, asked)
	}
	if r := review(&alrt.ApprovalRequest{ToolName: "bash"}, nil); r.Outcome != alrt.Rejected || len(asked) != 1 {
		t.Fatal("an approval that says nothing was put to the owner")
	}
	var q alrt.QuestionRequest
	if err := json.Unmarshal([]byte(`{"questions":[{"id":"q","question":"哪组？","multiSelect":true,"options":[{"label":"甲"},{"label":"乙","description":"慢"}]}]}`), &q); err != nil {
		t.Fatal(err)
	}
	if r := review(nil, &q); len(r.Answers) != 1 || r.Answers[0].ID != "q" || !slices.Equal(r.Answers[0].Selected, []string{"乙"}) || r.Answers[0].Custom != "" {
		t.Fatalf("%+v", r)
	}
	if p := asked[1]; !p.Multi || p.Approval || p.Options[1] != (connectors.Option{Label: "乙", Detail: "慢"}) {
		t.Fatalf("%+v", p)
	}
	reply = connectors.Reply{Text: "都不要"}
	if r := review(nil, &q); len(r.Answers[0].Selected) != 0 || r.Answers[0].Custom != "都不要" {
		t.Fatalf("%+v", r)
	}
	failed = errors.New("nobody answered")
	if r := review(ap, nil); r.Outcome != alrt.Rejected {
		t.Fatal("silence approved")
	}
}

func TestConnectorsUseTheNetworkSettingsAndOwnBots(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &credentials.MemorySecrets{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, _ := a.Settings()
	st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: "http://127.0.0.1:7897"}
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	proxy := a.ChatLinks.Proxy(t.Context())
	for raw, want := range map[string]string{"https://api.telegram.org/x": "http://127.0.0.1:7897", "http://127.0.0.1:9/x": ""} {
		u, _ := url.Parse(raw)
		via, err := proxy(u)
		got := ""
		if via != nil {
			got = via.String()
		}
		if err != nil || got != want {
			t.Errorf("%s goes through %q (%v), want %q", raw, got, err, want)
		}
	}
	if !a.ConnectorBot(bots.IndexID) || a.ConnectorBot("nobody") || a.ConnectorBot("org:coding") {
		t.Fatal("wrong bots can be reached")
	}
	if _, err = a.connectorTurn(t.Context(), connectors.Turn{Bot: "nobody", Session: "s"}); !errors.Is(err, errConnectorTurn) {
		t.Fatal("a cause went to the chat:", err)
	}
}

// The owner's chat knows what the owner told the bot; other people's does not.
func TestConnectorPromptKeepsOwnerNotesPrivate(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &credentials.MemorySecrets{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	bot, err := a.NewContact(bots.DirectoryBot{Name: "小助手", Soul: "帮忙"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ChangeBotNote(bot.ID, 0, "添加", 0, "喜欢简短的回复"); err != nil {
		t.Fatal(err)
	}
	b, err := a.chatBot(bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.prompt(true, true), "喜欢简短的回复") || strings.Contains(b.prompt(false, false), "喜欢简短的回复") {
		t.Fatal("the owner's notes went to the wrong chat")
	}
}
