package shell

import (
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

func TestConnectorSettings(t *testing.T) {
	s, _ := newShell(t)
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer hook.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	tt := ui.NewTester(s.View, 1200, 2300)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, tt.Texts())
		}
		tt.Frame()
	}
	shot := func(name string) {
		dir := os.Getenv("ALCOVE_SHOTS")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	p := &s.prefs.chatLinks
	click("通用")
	click("外部聊天")
	// Every platform's form draws, then the one that can run here is saved.
	for _, name := range connectors.Platforms {
		s.mu.Lock()
		p.form = editChatLink(connectors.Config{Platform: name})
		s.mu.Unlock()
		tt.Frame()
		if !tt.HasText("保存并启用") || !tt.HasText("敏感内容不外发") {
			t.Fatal(name, tt.Texts())
		}
		shot("chatlink-" + name)
	}
	click("保存连接")
	until(t, tt, s, func() bool { return !p.form.busy })
	if !p.form.failed || p.form.note == "" || len(p.list) != 0 {
		t.Fatal("an empty form was saved")
	}
	if !p.form.block || p.form.allow != "" {
		t.Fatal("the defaults are not the safe ones")
	}
	s.mu.Lock()
	p.form.cfg.Owner, p.form.port = " me ", strconv.Itoa(port)
	p.form.keys = connectors.Keys{Token: "test-chat-link-credential", Aux: hook.URL}
	p.form.allow = "53， 67"
	s.mu.Unlock()
	tt.Frame()
	click("测试连接")
	until(t, tt, s, func() bool { return !p.form.busy })
	if p.form.failed || len(p.list) != 0 {
		t.Fatal(p.form.note)
	}
	click("保存连接")
	until(t, tt, s, func() bool { return len(p.list) == 1 && p.form.cfg.ID != "" })
	cfg := p.form.cfg
	if !cfg.Enabled || cfg.Owner != "me" || len(cfg.Allow) != 2 || cfg.AllowSensitive || p.form.keys.Token != "" {
		t.Fatalf("%+v", p.form)
	}
	shot("chatlink-saved")
	click("停用连接")
	until(t, tt, s, func() bool { return !p.form.busy && !p.form.cfg.Enabled })
	click("收起 Webhook 连接")
	if p.form != nil {
		t.Fatal("the form stayed")
	}
	click("编辑 Webhook 连接")
	click("移除连接")
	if len(s.App.ChatLinks.List()) != 1 {
		t.Fatal("removed on the first click")
	}
	click("确认移除连接")
	until(t, tt, s, func() bool { return len(p.list) == 0 && p.form == nil })
}

// The pairing code shows until someone claims the bot, and those who were
// turned away can be let in from here.
func TestConnectorSettingsPairingAndPeople(t *testing.T) {
	people := []connectors.Person{{ID: "1", Name: "甲"}, {ID: "2"}, {ID: "3"}}
	if got := chatLinkStrangers(people, "2, 9"); len(got) != 2 || got[0].ID != "1" || got[1].ID != "3" {
		t.Fatal(got)
	}
	s, _ := newShell(t)
	// The proxy is a port nobody answers on, so nothing leaves the machine.
	st, _ := s.App.Settings()
	st.NetworkProxy.Mode, st.NetworkProxy.URL = "manual", "http://127.0.0.1:1"
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s.App.ChatLinks.Start(t.Context())
	defer s.App.ChatLinks.Close()
	cfg, err := s.App.ChatLinks.Save(connectors.Config{Platform: connectors.Telegram, Bot: "index", Enabled: true}, connectors.Keys{Token: "test-chat-link-credential"})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(s.View, 1200, 2300)
	tt.Frame()
	for _, label := range []string{"通用", "外部聊天", "编辑 Telegram 连接"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
		tt.Frame()
	}
	code := s.App.ChatLinks.Status(cfg.ID).PairCode
	if code == "" || !tt.HasText(code) {
		t.Fatal(code, tt.Texts())
	}
	copied := ""
	s.CopyText = func(text string) { copied = text }
	if err := tt.Click("复制配对码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if copied != code {
		t.Fatal(copied)
	}
}

// Emptying the field is the user's to do, and a connection bound to the wrong
// person can be taken back and paired again without making a new one.
func TestConnectorSettingsUnbind(t *testing.T) {
	s, _ := newShell(t)
	st, _ := s.App.Settings()
	st.NetworkProxy.Mode, st.NetworkProxy.URL = "manual", "http://127.0.0.1:1"
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s.App.ChatLinks.Start(t.Context())
	defer s.App.ChatLinks.Close()
	cfg, err := s.App.ChatLinks.Save(connectors.Config{Platform: connectors.Telegram, Bot: "index", Owner: "111", Allow: []string{"222"}, Enabled: true}, connectors.Keys{Token: "test-chat-link-credential"})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(s.View, 1200, 2300)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("通用")
	click("外部聊天")
	click("编辑 Telegram 连接")
	p := &s.prefs.chatLinks
	owner := func(set func(*chatLinkForm)) string {
		s.mu.Lock()
		set(p.form)
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		return p.form.cfg.Owner
	}
	if got := owner(func(f *chatLinkForm) { f.cfg.Owner = "" }); got != "" {
		t.Fatal("the emptied field was filled again:", got)
	}
	// Claimed in the chat while the form was open: that does fill it.
	if got := owner(func(f *chatLinkForm) { f.owner = "" }); got != "111" {
		t.Fatal("a claim does not show:", got)
	}
	if !tt.HasText("能做什么") {
		t.Fatal(tt.Texts())
	}
	click("解除绑定")
	if saved, _ := s.App.ChatLinks.Load(cfg.ID); saved.Owner != "111" {
		t.Fatal("unbound on the first click")
	}
	click("确认解除绑定")
	until(t, tt, s, func() bool { return p.form != nil && !p.form.busy && p.form.cfg.Owner == "" })
	tt.Frame()
	saved, _ := s.App.ChatLinks.Load(cfg.ID)
	code := s.App.ChatLinks.Status(cfg.ID).PairCode
	if saved.Owner != "" || len(saved.Allow) != 0 || !saved.Enabled || code == "" || !tt.HasText(code) || tt.HasText("绑错人了") {
		t.Fatalf("%+v %q\n%s", saved, code, tt.Texts())
	}
}

// The section follows the UI's language, also in what connectors reports.
func TestConnectorSettingsLanguage(t *testing.T) {
	defer i18n.Set("zh")
	words := []string{"已连接 @bot", "端口 80 已被占用，请换一个，8 秒后重连", "未启用。有回复还没送达：平台拒绝了请求（500）"}
	for _, text := range words {
		if got := chatLinkWords(text); got != text {
			t.Errorf("%q became %q in Chinese", text, got)
		}
	}
	s, _ := newShell(t)
	i18n.Set("en")
	for _, text := range words {
		if got := chatLinkWords(text); hanCopy(got) {
			t.Errorf("untranslated %q", got)
		}
	}
	tt := ui.NewTester(s.View, 1200, 2300)
	s.mu.Lock()
	s.page = PageSettings
	s.setSectionOpen("other:chatLinks", true)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("General"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	for _, name := range connectors.Platforms {
		s.mu.Lock()
		s.prefs.chatLinks.form = editChatLink(connectors.Config{Platform: name, ID: "x", Owner: "1"})
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		if !tt.HasText("Test connection") {
			t.Fatal(name, tt.Texts())
		}
		for _, text := range tt.Texts() {
			if hanCopy(text) {
				t.Errorf("%s: untranslated %q", name, text)
			}
		}
	}
}
