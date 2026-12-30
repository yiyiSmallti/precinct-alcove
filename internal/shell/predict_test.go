package shell

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Use the actual input surfaces, including a restored Index chat and the
// two ways of showing a local agent's session in the conversation view.
func TestPredictConversationInputs(t *testing.T) {
	const said = "检查一下发布进度"
	const reply = "构建已完成，等待审核。"
	const hint = "审核通过后提醒我"
	for _, kind := range []string{"index", "bot", viewConversation, viewACP} {
		t.Run(kind, func(t *testing.T) {
			s, tt := newShell(t)
			tt.SetSize(1280, 800)
			var calls atomic.Int32
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The desktop can check reachability with a separate GET /.
				if r.Method == http.MethodGet && r.URL.Path == "/" {
					w.WriteHeader(http.StatusOK)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				calls.Add(1)
				var req struct{ Messages []struct{ Content string } }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 1 || !strings.Contains(req.Messages[0].Content, said) || !strings.Contains(req.Messages[0].Content, reply) || strings.Contains(req.Messages[0].Content, attachHead) {
					t.Error("expected only the completed exchange")
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": hint}}}})
			}))
			defer server.Close()
			defer server.CloseClientConnections()
			cr, err := s.App.Creds.AddCustom("测试", server.URL, "openai-completions", "sk-test", "m")
			if err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			s.settings.DefaultCredential = cr.ID
			s.settings.Chat.SuggestPrompts = true
			st := s.settings
			s.mu.Unlock()
			if err := s.App.SaveSettings(st); err != nil {
				t.Fatal(err)
			}
			var input *string
			var next *nextPrompt
			switch kind {
			case "index":
				withPlugin(s, "inbox")
				data, err := json.Marshal([]savedEntry{{Out: &savedOut{ID: "history", Text: said, Delivered: true}}, {Item: &inboxItem{ID: "answer", Kind: "message", Text: reply}}})
				if err != nil {
					t.Fatal(err)
				}
				s.App.SaveInbox(dailySource, 1, 1, data)
				s.mu.Lock()
				s.plugins[0].Assistant = true
				s.openInboxLocked(dailySource) // Explicitly view the restored history.
				input = &s.chat(dailySource).input
				next = &s.chat(dailySource).next
				s.mu.Unlock()
			case "bot":
				m := bots.Message{ID: "history", Kind: "message", From: "me", Text: said + "\n\n" + attachHead + "\n- /tmp/a.png", TS: time.Now()}
				if _, err := s.App.Chats.Upsert(s.App.Identity.ID, "maker", m); err != nil {
					t.Fatal(err)
				}
				if _, err := s.App.Chats.Upsert(s.App.Identity.ID, "maker", bots.Message{ID: "answer", Kind: "message", From: "bot", Text: reply, TS: time.Now().Add(time.Second)}); err != nil {
					t.Fatal(err)
				}
				s.mu.Lock()
				s.loadContacts()
				s.mu.Unlock()
				until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })
				openBotPage(s, "maker")
				until(t, tt, s, func() bool { return len(s.bots.convs[s.page].Messages) == 2 && !s.bots.loading })
				s.mu.Lock()
				input = &s.botChatState(s.page).input
				next = &s.botChatState(s.page).next
				s.mu.Unlock()
			default:
				v := taskPage(t, s, t.TempDir())
				s.mu.Lock()
				tk := liveTerminal(t, s, v, "predict-agent", tasks.Terminal{Program: termsess.Claude, View: kind})
				tk.term.sessionStarted = true
				tk.term.restored = true
				if kind == viewACP {
					tk.term.acp = &acpState{}
				}
				tk.term.conv.Entries = []*events.Entry{{Key: "user", Kind: events.User, Text: said}, {Key: "reply", Kind: events.Assistant, Text: reply}}
				tk.session.Entries = tk.term.conv.Entries
				s.openTask(v, tk.meta.ID)
				input = &tk.input
				next = &tk.chat.next
				s.mu.Unlock()
			}
			tt.Frame()
			boardClick(t, tt, "消息")
			until(t, tt, s, func() bool { return calls.Load() > 0 })
			tt.Type("检查一下")
			close(release)
			until(t, tt, s, func() bool { return next.text == hint })
			tt.Frame()
			if tt.HasText("Tab 填入 · Esc 关闭") {
				t.Fatal("typed-text prediction still shown")
			}
			tt.Key(0, ui.KeyTab)
			tt.Frame()
			if *input != "检查一下" {
				t.Fatalf("prediction replaced a draft: %q", *input)
			}
			boardClick(t, tt, "消息")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(0, ui.KeyBackspace)
			tt.Frame()
			shot(t, tt, "next-"+kind)
			if *input != "" || tt.HasText("预测") || tt.HasText("Tab 填入 · Esc 关闭") {
				t.Fatal("prediction changed the draft or added a row")
			}
			if kind == viewACP {
				tt.Key(0, ui.KeyEscape)
				tt.Frame()
				tt.Key(0, ui.KeyTab)
				tt.Frame()
				if *input != "" || next.text != "" || calls.Load() != 1 {
					t.Fatal("dismissed suggestion returned")
				}
				return
			}
			tt.Key(0, ui.KeyTab)
			tt.Frame()
			if *input != hint || calls.Load() != 1 {
				t.Fatalf("Tab got %q after %d calls", *input, calls.Load())
			}
		})
	}
}

func TestNextPromptScope(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.Chat.SuggestPrompts = true
	ch := &botChat{}
	for _, ct := range []app.Contact{{ID: "org:shared", Home: s.App.Identity.ID}, {ID: "remote", Home: "elsewhere"}, {ID: "managed", Home: s.App.Identity.ID, Source: bots.SourceOrg}} {
		if s.bots.convs == nil {
			s.bots.convs = map[string]bots.Conversation{}
		}
		s.bots.convs[botPage(ct.Home, ct.ID)] = bots.Conversation{Messages: []bots.Message{{ID: "q", From: "me", Text: "问题"}, {ID: "a", From: "bot", Text: "回复"}}}
		if s.botSuggestion(ct, ch, false) != nil {
			t.Fatal("unexpected request for managed or remote chat")
		}
	}
}
