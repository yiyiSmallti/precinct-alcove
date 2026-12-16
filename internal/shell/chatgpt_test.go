package shell

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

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
}
