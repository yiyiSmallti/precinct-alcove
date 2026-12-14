package shell

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// The ChatGPT subscription's form: no API key, a sign-in that connects it,
// the account it is connected as, and the way out — which tells the next
// runtime to drop dsh's record of it.
func TestSettingsChatGPTLogin(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("ChatGPT（Codex 订阅）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("ChatGPT 登录") {
		t.Fatalf("the form has no ChatGPT 登录; texts: %v", tt.Texts())
	}
	if tt.HasText("API key") {
		t.Fatalf("the ChatGPT form should take no API key; texts: %v", tt.Texts())
	}
	// A sign-in in flight says so, and a failed one stays and says so.
	run := &chatgptLoginUI{cancel: func() {}}
	s.mu.Lock()
	s.form.chatgpt = run
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("正在打开 ChatGPT 的登录页") {
		t.Fatalf("the form says nothing of the opening; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	run.flow = &credentials.ChatGPTFlow{}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("已在浏览器打开 ChatGPT 的登录页") {
		t.Fatalf("the form says nothing of the sign-in; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	s.chatgptDone(s.form.gen, run, func() {}, nil, errors.New("回调地址 127.0.0.1:1455 被占用"))
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("ChatGPT 登录失败") || !tt.HasText("被占用") {
		t.Fatalf("the form says nothing of the failure; texts: %v", tt.Texts())
	}
	// A finished sign-in connects the account on its own.
	auth := &credentials.ChatGPTAuth{
		Access: "acc", Refresh: "ref", Expires: time.Now().Add(time.Hour),
		AccountID: "acct-1", Email: "zc@example.com", Plan: "pro",
	}
	run2 := &chatgptLoginUI{cancel: func() {}}
	s.mu.Lock()
	s.form.chatgpt = run2
	s.chatgptDone(s.form.gen, run2, func() {}, auth, nil)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.form.provider == "" })
	cred, ok := s.chatgptCred()
	if !ok || cred.Label != "zc@example.com" || cred.Provider != credentials.ChatGPT {
		t.Fatalf("creds: %+v", s.creds)
	}
	key, err := s.App.Creds.Key(cred.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := credentials.ChatGPTGrantOf(key); err != nil || got.AccountID != "acct-1" || got.Plan != "pro" {
		t.Fatalf("the stored grant: %+v (%v)", got, err)
	}
	// The connected form names the account, and 退出登录 takes it away. The
	// box above shows the same name as text, so the form opens directly.
	s.mu.Lock()
	s.formGen++
	s.form = credForm{provider: "ChatGPT（Codex 订阅）", open: true, gen: s.formGen}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("zc@example.com · pro") {
		t.Fatalf("the form does not name the account; texts: %v", tt.Texts())
	}
	if err := tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		_, on := s.chatgptCred()
		return !on
	})
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.App.Creds.Path), "chatgpt-logout")); err != nil {
		t.Fatalf("a sign-out should tell the next runtime: %v", err)
	}
}
