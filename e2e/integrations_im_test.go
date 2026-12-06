//go:build e2e

// The daily assistant's QQ and WeChat private chats, against a local stand-in
// for both platforms (PRECINCT_E2E_IM_URL) and the isolated fixture build of
// @precinct/daily (DOVETAIL_DAILY_IM_FIXTURE_TGZ), on a real Alcove core
// with Index. Writes e2e/report/daily-im.md.
//
// Ways this can fail, each checked below:
//   - connecting a channel shows no pairing code;
//   - a stranger's message reaches the assistant, the pairing code is not
//     needed, a duplicate delivery is answered twice, or a private reply
//     token reaches the model or readable state;
//   - after a restart the binding or the cursor is lost, so old messages are
//     answered again;
//   - unbinding with a reply pending keeps the channel's credentials, or the
//     old reply is delivered to the chat bound next.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

type imIncoming struct {
	ID, Sender, Chat, Text, ContextToken string
	At                                   time.Time
}

type imTestEndpoint struct {
	mu      sync.Mutex
	items   map[string][]imIncoming
	replies map[string][]map[string]string
	cursors map[string]int
	refused map[string]bool
	attempt map[string]int
}

func (f *imTestEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	channel, op, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if channel != "qq" && channel != "wechat" {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && op == "events":
		raw := r.URL.Query().Get("cursor")
		cur, _ := strconv.Atoi(raw)
		items := f.items[channel]
		if cur < 0 || cur > len(items) {
			http.Error(w, "bad cursor", http.StatusBadRequest)
			return
		}
		f.cursors[channel] = cur
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items[cur:], "next": strconv.Itoa(len(items))})
	case r.Method == http.MethodPost && op == "reply":
		var reply map[string]string
		if err := json.NewDecoder(r.Body).Decode(&reply); err != nil {
			http.Error(w, "bad reply", http.StatusBadRequest)
			return
		}
		id := reply["id"]
		f.attempt[id]++
		if f.refused[id] {
			http.Error(w, "fixture is temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		f.replies[channel] = append(f.replies[channel], reply)
	default:
		http.NotFound(w, r)
	}
}

func (f *imTestEndpoint) push(channel string, items ...imIncoming) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[channel] = append(f.items[channel], items...)
	return len(f.items[channel])
}

func (f *imTestEndpoint) consumed(channel string, cursor int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursors[channel] == cursor
}

func (f *imTestEndpoint) replyCount(channel, id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, reply := range f.replies[channel] {
		if reply["id"] == id {
			count++
		}
	}
	return count
}

func (f *imTestEndpoint) refuse(id string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[id] = on
}

func (f *imTestEndpoint) attempted(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempt[id] > 0
}

func (f *imTestEndpoint) replied(channel string, m imIncoming) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, reply := range f.replies[channel] {
		contextToken := ""
		if channel == "wechat" {
			contextToken = m.ContextToken
		}
		if reply["id"] == m.ID && reply["sender"] == m.Sender && reply["chat"] == m.Chat &&
			reply["context"] == contextToken && reply["key"] != "" && strings.Contains(reply["text"], m.Text) {
			return true
		}
	}
	return false
}

func TestDailyIMIntegrations(t *testing.T) {
	source := os.Getenv("DOVETAIL_DAILY_IM_FIXTURE_TGZ")
	if source == "" {
		t.Skip("set DOVETAIL_DAILY_IM_FIXTURE_TGZ to the isolated end-to-end fixture")
	}
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "日常助手 QQ、微信私聊端到端验收（Index）", file: "daily-im.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · 本地平台替身 · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	f := &imTestEndpoint{items: map[string][]imIncoming{}, replies: map[string][]map[string]string{},
		cursors: map[string]int{}, refused: map[string]bool{}, attempt: map[string]int{}}
	im := httptest.NewServer(f)
	defer im.Close()
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bot := &moreModel{}
	model.Respond = bot.respond
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(work, "alcove")
	ui := &pages{m: map[string]string{}}
	view := &inboxView{items: map[string]map[string]any{}}
	secrets := &memSecrets{m: map[string][]byte{}}
	// One configuration (and keychain) across the restart, as on a device.
	cfg := testConfig(t, work, app.Config{
		DataDir: data, TrustedKeys: []ed25519.PublicKey{pub},
		Secrets: secrets, Answerer: &scriptedAnswerer{outcome: "allowed-once"},
		SidecarUI: ui, Inbox: view.post,
	})
	var a *app.App
	start := func() error {
		var err error
		a, err = app.New(cfg)
		if err != nil {
			return err
		}
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+data, "PRECINCT_E2E_IM_URL="+im.URL)
		return a.Start(ctx)
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	if _, err := a.Creds.Add("测试模型", "deepseek-official", model.URL, "sk-e2e-im", ""); err != nil {
		t.Fatal(err)
	}
	tgz := filepath.Join(work, filepath.Base(source))
	if err := copyFile(source, tgz); err != nil {
		t.Fatal(err)
	}
	signature, err := sig.Sign(tgz, private)
	if err == nil {
		err = os.WriteFile(tgz+".sig", []byte(signature), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	plan, err := a.Plugins.Prepare(ctx, tgz)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.OK() {
		t.Fatalf("daily package: %v", plan.Problems)
	}
	if _, err := a.InstallPlugin(ctx, plan); err != nil {
		t.Fatal(err)
	}
	page := func() string { return ui.get(dailyPlugin + "#channels") }
	if err := waitFor(func() bool { return strings.Contains(page(), "微信") && strings.Contains(page(), "QQ") }, time.Minute); err != nil {
		t.Fatal(err)
	}
	action := func(id string) error {
		call, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return a.Sidecars.UIAction(call, dailyPlugin, "channels", id, json.RawMessage(`{"values":{}}`))
	}
	type channelSpec struct{ key, title string }
	channels := []channelSpec{{"qq", "QQ"}, {"wechat", "微信"}}
	codePattern := regexp.MustCompile(`绑定码[：: ]*([0-9]{6})`)
	bindCode := func(c channelSpec) (string, error) {
		code := ""
		err := action(c.key + ":pair")
		if err == nil {
			err = waitFor(func() bool {
				var pg struct {
					Sections []struct{ Title, Description string }
				}
				_ = json.Unmarshal([]byte(page()), &pg)
				for _, section := range pg.Sections {
					if section.Title == c.title {
						match := codePattern.FindStringSubmatch(section.Description)
						if len(match) == 2 {
							code = match[1]
							return true
						}
					}
				}
				return false
			}, 18*time.Second)
		}
		return code, err
	}
	for _, c := range channels {
		code, err := bindCode(c)
		if err != nil {
			t.Logf("%s channel did not display its pairing code", c.key)
		}
		r.step(c.title+" 在消息通道点击连接并生成私聊绑定码", err, "")
		if err != nil {
			return
		}
		at := time.Now().UTC()
		message := imIncoming{ID: c.key + "-1", Sender: "owner", Chat: "private-owner",
			Text: c.title + " 验收回声", ContextToken: "e2e-context-" + c.key, At: at.Add(time.Millisecond)}
		outside := imIncoming{ID: c.key + "-external", Sender: "someone-else", Chat: "other-private",
			Text: "e2e-foreign-" + c.key, At: at}
		cursor := f.push(c.key, outside, imIncoming{ID: "bind-" + c.key, Sender: "owner",
			Chat: "private-owner", Text: code, At: at}, message, message)
		err = waitFor(func() bool { return f.consumed(c.key, cursor) && f.replied(c.key, message) }, 90*time.Second)
		if err == nil && (f.replyCount(c.key, message.ID) != 1 || f.replyCount(c.key, outside.ID) != 0 ||
			bot.saw(outside.Text) || bot.saw(message.ContextToken)) {
			err = fmt.Errorf("duplicate, unbound message or private reply token crossed the boundary")
		}
		if err == nil {
			contents, readErr := os.ReadFile(filepath.Join(data, "bot", "alcove-daily-host.json"))
			if readErr != nil {
				err = readErr
			} else if strings.Contains(string(contents), message.ContextToken) {
				err = fmt.Errorf("a private reply token was written to readable state")
			}
		}
		r.step(c.title+" 忽略陌生人，绑定账号私聊唤起真实助手，重复投递只回复一次", err, "")
		if err != nil {
			return
		}
	}

	a.Close()
	a = nil
	if err := start(); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(func() bool {
		state, ok := a.Sidecars.Status(dailyPlugin)
		return ok && state.State == sidecar.Running
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, c := range channels {
		m := imIncoming{ID: c.key + "-2", Sender: "owner", Chat: "private-owner",
			Text: c.title + " 重启后回声", ContextToken: "e2e-private-restart-" + c.key, At: time.Now().UTC()}
		cursor := f.push(c.key, m)
		err := waitFor(func() bool { return f.consumed(c.key, cursor) && f.replied(c.key, m) }, 90*time.Second)
		if err == nil && (f.replyCount(c.key, c.key+"-1") != 1 || bot.saw(m.ContextToken)) {
			err = fmt.Errorf("replayed a delivered event or exposed the reply token")
		}
		r.step(c.title+" 重启后沿用绑定与游标，只回复新消息", err, "")
		if err != nil {
			return
		}
		// A rejected delivery stays pending in the real engine. Rebinding
		// must never reroute that pending reply to the new private chat.
		late := imIncoming{ID: c.key + "-old-pending", Sender: m.Sender, Chat: m.Chat,
			Text: c.title + " 旧会话的迟到回复", ContextToken: m.ContextToken, At: time.Now().UTC()}
		f.refuse(late.ID, true)
		f.push(c.key, late)
		err = waitFor(func() bool { return f.attempted(late.ID) }, 60*time.Second)
		if err == nil {
			err = action(c.key + ":unbind")
		}
		if err == nil {
			err = waitFor(func() bool {
				_, statErr := os.Stat(filepath.Join(data, "im-fixture-"+c.key))
				return os.IsNotExist(statErr)
			}, 15*time.Second)
		}
		r.step(c.title+" 有待重试回复时解绑，删除凭据并停止通道", err, "")
		if err != nil {
			return
		}
		code, err := bindCode(c)
		if err == nil {
			f.refuse(late.ID, false)
			at := time.Now().UTC()
			pair := imIncoming{ID: "rebind-" + c.key, Sender: "new-owner", Chat: "new-private-owner", Text: code, At: at}
			current := imIncoming{ID: "new-message-" + c.key, Sender: pair.Sender, Chat: pair.Chat,
				Text: c.title + " 改绑后的新会话", ContextToken: "synthetic-new-context-" + c.key, At: at.Add(time.Millisecond)}
			f.push(c.key, pair, current)
			err = waitFor(func() bool { return f.replied(c.key, current) }, 60*time.Second)
		}
		if err == nil && f.replyCount(c.key, late.ID) != 0 {
			err = fmt.Errorf("the old pending reply was delivered after rebind")
		}
		r.step(c.title+" 改绑后，新会话能回复且旧回复失效", err, "")
		if err != nil {
			return
		}
	}
	r.skip("QQ 和微信真实账号收发", "待获准的 QQ 机器人应用和微信本人扫码账号")
}
