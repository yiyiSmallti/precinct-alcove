package shell

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestChatGPTContextWindow(t *testing.T) {
	s, tt := newShell(t)
	const model = "gpt-window"
	cr, err := s.App.Creds.AddChatGPT("ChatGPT", credentials.ChatGPTAuth{
		Access: "fixture", Refresh: "fixture", Expires: time.Now().Add(time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.Creds.SaveChatGPTModels(cr.ID, []byte(`[{"id":"gpt-window","context_window":272000,"max_context_window":872000}]`)); err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabModel
	// Exercise the cached catalog without contacting a service.
	s.modelLists = map[string]bool{cr.ID: true}
	s.openPick(s.creds[0])
	s.picks[cr.ID].fetching = false
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	clickService(t, tt, "调整上下文与思考强度")
	if !tt.HasText("自动（272K）") || !tt.HasText("最大 872K") {
		t.Fatalf("missing default or maximum: %v", tt.Texts())
	}
	clickService(t, tt, "自动（272K）")
	if !tt.HasText("500K") {
		t.Fatalf("missing intermediate size: %v", tt.Texts())
	}
	clickService(t, tt, "872K（最大）")
	if !tt.HasText("上下文 872K") || !tt.HasText("默认 272K") {
		t.Fatalf("model row did not follow the selection: %v", tt.Texts())
	}
	clickService(t, tt, "保存")
	until(t, tt, s, func() bool { return len(s.picks) == 0 })
	saved, err := s.App.Creds.Get(cr.ID)
	if err != nil || saved.Context[model] != 872000 {
		t.Fatalf("saved context: %v, %v", saved.Context, err)
	}
	if _, limit := s.runModel(saved); limit != 872000 {
		t.Fatalf("composer context: %d", limit)
	}
	openWorkspace(s, "rt1")
	tt.Frame()
	for _, step := range []string{"模型与思考强度", "上下文上限", "自动（272K）"} {
		clickService(t, tt, step)
	}
	until(t, tt, s, func() bool { _, limit := s.runModel(s.creds[0]); return limit == 272000 })
}

func TestChatGPTSettings(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("ChatGPT"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("使用 ChatGPT 登录") || tt.HasText("粘贴 ChatGPT 的 API 密钥") {
		t.Fatal(tt.Texts())
	}
	oldLogin, oldOpen := loginChatGPT, openURL
	t.Cleanup(func() { loginChatGPT, openURL = oldLogin, oldOpen })
	opened := false
	openURL = func(string) { opened = true }
	cancelled := make(chan struct{})
	loginChatGPT = func(_ *app.App, ctx context.Context, open func(string)) (credentials.ChatGPTAuth, error) {
		open("https://auth.openai.com/oauth/authorize")
		<-ctx.Done()
		close(cancelled)
		return credentials.ChatGPTAuth{}, ctx.Err()
	}
	if err := tt.Click("使用 ChatGPT 登录"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return opened })
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("login did not cancel")
	}
	if err := tt.Click("ChatGPT"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	loginChatGPT = func(_ *app.App, _ context.Context, _ func(string)) (credentials.ChatGPTAuth, error) {
		return credentials.ChatGPTAuth{}, errors.New("授权未完成")
	}
	tt.Click("使用 ChatGPT 登录")
	until(t, tt, s, func() bool { return s.form.err != "" })
	if len(s.creds) != 0 {
		t.Fatal("saved failed login")
	}
	loginChatGPT = func(_ *app.App, _ context.Context, _ func(string)) (credentials.ChatGPTAuth, error) {
		return credentials.ChatGPTAuth{Access: "fixture-access", Refresh: "fixture-refresh", Expires: time.Now().Add(time.Hour).UnixMilli()}, nil
	}
	tt.Click("使用 ChatGPT 登录")
	until(t, tt, s, func() bool { return !s.form.open && len(s.creds) == 1 })
	cr := s.creds[0]
	if cr.Provider != credentials.ChatGPT || cr.Label != "ChatGPT 个人" || s.picks[cr.ID] == nil || s.settings.DefaultCredential != cr.ID {
		t.Fatalf("did not connect: %#v", cr)
	}
	// This shell has no bundled runtime. The fallback must be identified and
	// leave a way to retry without deleting the account.
	until(t, tt, s, func() bool { return !s.picks[cr.ID].fetching })
	if !tt.HasText("刷新列表") || !tt.HasText("当前显示内置列表") {
		t.Fatal(tt.Texts())
	}
	if _, err := s.App.Creds.SaveChatGPTModels(cr.ID, []byte(`[{"id":"new-chatgpt-model"}]`)); err != nil {
		t.Fatal(err)
	}
	s.reload()
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("管理模型"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.picks[cr.ID] != nil && !s.picks[cr.ID].fetching })
	if !tt.HasText("当前显示上次获取的列表") || !tt.HasText("new-chatgpt-model") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("刷新列表"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.picks[cr.ID].fetching })
	if !s.picks[cr.ID].has("new-chatgpt-model") {
		t.Fatal("retry lost cached selection")
	}
}
