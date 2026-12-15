package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/vault"
)

func TestVaultChat(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	v.draftRuntime = "index"
	v.draft = "看看订单状态"
	tt.Frame()
	open := func() {
		boardClick(t, tt, "加到这条消息")
		boardClick(t, tt, "保险库…")
		tt.Advance(time.Second)
		tt.Frame()
	}
	fill := func(label, value string) {
		boardClick(t, tt, label+"输入框")
		tt.Type(value)
		tt.Frame()
	}
	const pass = "example master pass"
	const secret = "private-example-key"
	open()
	fill("主密码", pass)
	fill("确认主密码", pass)
	boardClick(t, tt, "创建保险库")
	until(t, tt, s, func() bool { return s.vault != nil && !s.vault.busy })
	tt.Frame()
	fill("凭证名称", "orders")
	fill("HTTPS 接口地址", "https://example.com/orders")
	fill("令牌", secret)
	if strings.Contains(strings.Join(tt.Texts(), " "), secret) {
		t.Fatal("unmasked credential")
	}
	timelineShot(t, tt, "vault-add")
	boardClick(t, tt, "保存凭证")
	if !tt.HasText("插入名称") {
		t.Fatal(tt.Texts())
	}
	timelineShot(t, tt, "vault-list")
	boardClick(t, tt, "立即锁定")
	if s.App.Vault.Unlocked() || v.draft != "看看订单状态" || len(v.tasks) != 0 {
		t.Fatal("vault leaked into chat or not locked")
	}
	open()
	fill("主密码", pass)
	boardClick(t, tt, "解锁")
	until(t, tt, s, func() bool { return s.vault != nil && !s.vault.busy })
	tt.Frame()
	boardClick(t, tt, "插入名称")
	if s.vault != nil || v.draft != "看看订单状态\n\n请调用 alcove_vault_get，使用保险库凭证「orders」。" || len(v.tasks) != 0 {
		t.Fatal("unexpected chat draft")
	}
	open()
	boardClick(t, tt, "删除")
	boardClick(t, tt, "确认删除")
	if tt.HasText("orders") {
		t.Fatal("not deleted")
	}
	boardClick(t, tt, "立即锁定")
	v.draftRuntime = "codex"
	if s.canVault(v, nil) {
		t.Error("unsupported executor offered vault")
	}
}

func TestVaultApprovalCard(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-vault-task"}
	r.status(s, "running")
	r.user(s, "查订单")
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Runtime = "index"
	if err := s.App.Vault.Create([]byte("test vault master")); err != nil {
		t.Fatal(err)
	}
	defer s.App.Vault.Lock()
	review := vault.Review{Workspace: v.ws.ID, Session: r.sid, Entry: vault.Entry{Name: "orders", URL: "https://example.com/orders", Auth: vault.Bearer}}
	for _, tc := range []struct {
		preview, label string
		ok             bool
	}{{"", "拒绝", false}, {"", "允许一次", true}, {`{"n":2}`, "仅返回状态码", false}, {`{"n":2}`, "分享正文", true}} {
		review.Preview = tc.preview
		done := make(chan bool, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		go func() { done <- s.ConfirmVault(ctx, review) }()
		until(t, tt, s, func() bool { return tk.vaultAsk != nil || len(done) > 0 })
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tc.label == "允许一次" {
			timelineShot(t, tt, "vault-review")
		}
		boardClick(t, tt, tc.label)
		if got := <-done; got != tc.ok {
			t.Errorf("unexpected approval for %s", tc.label)
		}
		cancel()
	}
	tk.meta.Permission = permission.Plan
	if s.ConfirmVault(t.Context(), review) {
		t.Fatal("plan mode allowed")
	}
}

func TestVaultAutoFieldsAndCancel(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-autofill"}
	r.status(s, "running")
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Runtime = "index"
	tk.input = "保留草稿"
	if err := s.App.Vault.Create([]byte("vault test example")); err != nil {
		t.Fatal(err)
	}
	defer s.App.Vault.Lock()
	for _, tc := range []struct{ auth, label string }{{vault.Password, "密码"}, {vault.Bearer, "令牌"}, {vault.APIKey, "密钥"}, {vault.Basic, "密码"}} {
		review := vault.Review{Collect: true, Workspace: v.ws.ID, Session: r.sid, Entry: vault.Entry{Name: "orders", Auth: tc.auth}}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		done := make(chan bool, 1)
		go func() { done <- s.ConfirmVault(ctx, review) }()
		until(t, tt, s, func() bool { return tk.vaultAsk != nil || len(done) > 0 })
		tt.Frame()
		if tt.HasText("用户名输入框") != (tc.auth == vault.Basic) || !tt.HasText(tc.label+"输入框") {
			t.Fatal(tt.Texts())
		}
		boardClick(t, tt, tc.label+"输入框")
		tt.Type("synthetic password")
		tt.Frame()
		if tc.auth == vault.Password {
			v.current = ""
			tt.Frame()
			v.current = r.sid
		} else if tc.auth == vault.APIKey {
			cancel()
		} else {
			boardClick(t, tt, "取消")
		}
		if <-done || s.vault != nil || tk.input != "保留草稿" {
			t.Fatal("cancel did not clear vault or preserve draft")
		}
		cancel()
		tt.Frame()
	}
	rows, err := s.App.Vault.List(v.ws.ID)
	if err != nil || len(rows) != 0 {
		t.Fatal("cancel stored an entry")
	}
}
