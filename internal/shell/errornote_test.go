package shell

// 出错的同一个样子 (queue-r5-states 2)：中文一句原因 + 一个主动作，英文原始
// 错误收进「详情」；模型繁忙要能「重试」。

import (
	"strings"
	"testing"
)

// TestFailureOf: the words and the action a failure gets.
func TestFailureOf(t *testing.T) {
	for _, c := range []struct {
		name   string
		raw    string
		reason string
		action failAction
	}{
		{"busy", "529 overloaded: the model provider is busy", "模型服务现在很忙，这一轮没跑完", actRetry},
		{"rate", "429 Too Many Requests", "请求太频繁，被模型服务限流了", actRetry},
		{"key", "401 invalid api key", "模型服务的 API 密钥无效", actKey},
		{"forbidden", "403 Forbidden", "模型服务拒绝访问", actModel},
		{"permission", "403 authentication succeeded but scope is missing", "模型服务拒绝访问", actModel},
		{"explicit invalid key", "403 invalid_api_key", "模型服务的 API 密钥无效", actKey},
		{"context", "maximum context length exceeded", "对话超出了这个模型的上下文上限", actNone},
		{"network", "fetch failed: ECONNREFUSED", "连不上模型服务", actRetry},
		{"missing runtime", "Codex 运行时未安装或未就绪", "", actInstall},
		{"unknown", "创建独立副本失败：fatal: not a git repository", "创建独立副本失败：fatal: not a git repository", actRetry},
	} {
		f := failureOf(c.raw)
		if c.reason != "" && f.Reason != c.reason {
			t.Errorf("%s: reason = %q, want %q", c.name, f.Reason, c.reason)
		}
		if f.Action != c.action {
			t.Errorf("%s: action = %v, want %v", c.name, f.Action, c.action)
		}
		if c.reason != "" && f.Reason != c.reason {
			t.Errorf("%s: the reason is not in the user's words: %q", c.name, f.Reason)
		}
	}
	// A known failure keeps the service's own words, folded.
	if f := failureOf("529 overloaded"); !strings.Contains(f.Raw, "529") {
		t.Errorf("raw error not kept for 详情: %q", f.Raw)
	}
	// A message that says it all needs no fold.
	if f := failureOf("创建独立副本失败：x"); f.Raw != "" {
		t.Errorf("a one-line message was duplicated in 详情: %q", f.Raw)
	}
}

const magpieDenied = `403: {"code":null,"message":"model opencode-go/deepseek-v4.1-flash is not one of the models ticked for OpenCode Go in magpie, so magpie doesn't send it there; tick deepseek-v4.1-flash in that provider's models to use it, or ask for one that is ticked","param":null,"type":"permission_error"}`

func TestUnselectedModelNotice(t *testing.T) {
	// A saved notice from an older client can still carry the wrong headline.
	f := noticeFailure(noticeParts("模型服务不认这个 key，请到设置里检查（" + magpieDenied + "）"))
	if f.Provider != "opencode-go" || f.Action != actModel || f.Raw != magpieDenied ||
		failReason(&f) != "Magpie 未启用这个模型" || !strings.Contains(f.Note, "opencode-go/deepseek-v4.1-flash") {
		t.Fatalf("unexpected failure: %+v", f)
	}
}

func TestUnselectedModelCard(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	e := &ev{sid: "chat-model"}
	e.user(s, "你好")
	e.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "error", "message": magpieDenied}})
	s.mu.Lock()
	v.tasks[e.sid].meta.Runtime = "index"
	s.openTask(v, e.sid)
	s.mu.Unlock()
	tt.Frame()
	for _, want := range []string{"Magpie 未启用这个模型", "opencode-go/deepseek-v4.1-flash", "换模型", "详情"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}
	for _, bad := range []string{"密钥无效", "不认这个 key", "去设置", "models ticked"} {
		if tt.HasText(bad) {
			t.Fatalf("wrong guidance %q: %v", bad, tt.Texts())
		}
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("models ticked") {
		t.Fatalf("missing original detail: %v", tt.Texts())
	}
}

// TestFailedTurnSaysWhy: a turn that ended in a busy model says so in one
// Chinese sentence with 重试, and the English error is behind 详情.
func TestFailedTurnSaysWhy(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	e := &ev{sid: "chat-busy"}
	e.user(s, "修一下 build.sh")
	e.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "error",
		"error": map[string]any{"message": "529 overloaded: the model provider is busy, retried 3 times", "code": "OVERLOADED", "status": 529}}})
	s.mu.Lock()
	if tk := v.tasks["chat-busy"]; tk != nil {
		tk.meta.Runtime = "index"
	}
	s.openTask(v, "chat-busy")
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("模型服务现在很忙") {
		t.Fatalf("the failure is not said in the user's words; texts: %v", tt.Texts())
	}
	if !tt.HasText("重试") {
		t.Fatalf("a busy model cannot be retried; texts: %v", tt.Texts())
	}
	if tt.HasText("529 overloaded") {
		t.Fatalf("the raw error stands on its own; texts: %v", tt.Texts())
	}
	if !tt.HasText("详情") {
		t.Fatalf("no 详情 to unfold; texts: %v", tt.Texts())
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("详情 does not open: %v", err)
	}
	tt.Frame()
	if !tt.HasText("529 overloaded") {
		t.Fatalf("详情 does not show the raw error; texts: %v", tt.Texts())
	}
	// 重试 sends the turn on again: the task is taken up anew.
	s.mu.Lock()
	was := s.view("w1").tasks["chat-busy"].meta.UpdatedAt
	s.mu.Unlock()
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("重试 does not work: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	after := s.view("w1").tasks["chat-busy"].meta.UpdatedAt
	s.mu.Unlock()
	if !after.After(was) {
		t.Fatal("重试 did not send the task on again")
	}
}
