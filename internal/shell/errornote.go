package shell

// 出错：一句中文说清为什么，一个主动作（重试 / 换模型 / 重新安装），英文原始
// 错误收进「详情」。(queue-r5-states 2)

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// failAction is the one way out an error offers.
type failAction uint8

const (
	actRetry   failAction = iota // send the turn on again
	actModel                     // switch the model from the chip
	actInstall                   // where executors are installed
	actKey                       // the service's key, in 模型服务
	actAccount                   // which CLI account is current
	actNone                      // nothing to do about it here
)

// failure is what a failed turn or a failed send amounts to, in words a user
// can act on: why, in one sentence what it cost and what to do (Note), the
// action that answers it, and the service's own words, kept for 详情.
type failure struct {
	Reason string
	Note   string
	Action failAction
	// Provider is the route named by the service error, when it includes
	// one. It keeps a later model switch from relabeling an old failure with
	// the current default service.
	Provider string
	Raw      string // the raw error, "" when Reason says it all
}

// failureOf names a failure and what to do about it. The service's own text
// (usually English) is kept as Raw and never stands on its own.
func failureOf(raw string) failure {
	low := strings.ToLower(raw)
	known := func(reason, note string, action failAction) failure {
		return failure{Reason: reason, Note: note, Action: action, Provider: providerInError(raw), Raw: strings.TrimSpace(raw)}
	}
	access, model := events.ClassifyModelAccess(raw)
	switch {
	case strings.Contains(low, "invalid_encrypted_content"):
		// Codex history holds reasoning only its own account can read.
		return known(tx("这个任务的历史来自另一个账号"), tx("换回原来的账号可以继续；也可以新开任务，用现在的账号做。"), actAccount)
	case access == events.ModelNotSelected:
		return known(tx("Magpie 未启用这个模型"), fmt.Sprintf(tx("请在 Magpie 的模型列表中勾选 %s 后重试，或换用已启用的模型。"), model), actModel)
	case access == events.AccessDenied:
		return known(tx("模型服务拒绝访问"), tx("请检查账号权限和可用模型，或换一个模型重试。"), actModel)
	case containsAny(low, "529", "503", "overloaded", "service unavailable"):
		return known(tx("模型服务现在很忙，这一轮没跑完"), tx("已经做完的步骤都在，稍等一会儿重试，会从这里接着做。"), actRetry)
	case containsAny(low, "429", "rate limit", "rate_limit", "too many requests"):
		return known(tx("请求太频繁，被模型服务限流了"), tx("这一轮停在这里，已经做完的步骤都在；过一会儿重试就行。"), actRetry)
	case access == events.KeyRejected:
		return known(tx("模型服务的 API 密钥无效"), tx("服务没有接受这个密钥，这一轮没有开始；在设置里换好密钥，再发一次就行。"), actKey)
	case containsAny(low, "context length", "context_length", "context window", "too long", "maximum context"):
		return known(tx("对话超出了这个模型的上下文上限"), tx("这个任务没法再往下接；换一个上下文更大的模型，或者开个新任务接着做。"), actNone)
	case containsAny(low, "econnrefused", "enotfound", "etimedout", "timeout", "timed out", "fetch failed", "socket hang up", "connection refused"):
		return known(tx("连不上模型服务"), tx("这一轮没跑完，已经做完的步骤都在；检查网络或服务地址后重试。"), actRetry)
	case strings.Contains(raw, " runtime unavailable."), strings.Contains(raw, "未安装") || strings.Contains(raw, "未就绪"):
		return failure{Reason: raw, Note: tx("装好之前这个任务没法继续。"), Action: actInstall}
	}
	// Nothing known: the message itself is the reason, in one line.
	return failure{Reason: oneLine(raw), Note: tx("这一轮停在了这里，已经做完的步骤都在。"), Action: actRetry}
}

// providerInError finds a route the runtime or SDK included in its error.
// This is more reliable than the current default credential because a task
// can fail after the user has switched the model for later messages.
func providerInError(raw string) string {
	low := strings.ToLower(raw)
	for _, p := range credentials.Providers {
		if strings.Contains(low, strings.ToLower(p.ID)+"/") {
			return p.ID
		}
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// errorCard is how every failure looks, wherever it is drawn: the reason in
// one sentence, the way out beside it, and the raw error behind 详情.
func (s *Shell) errorCard(c *ui.Context, pal *palette, key string, f failure, retry func()) {
	t := c.Theme()
	if f.Action == actKey {
		name := s.serviceName()
		if f.Provider != "" {
			if p, ok := credentials.ProviderOf(f.Provider); ok {
				name = p.Name
			}
		}
		if name != "" {
			f.Reason = name + tx(" 的 API 密钥无效")
		}
	}
	// One sentence of what happened and what it cost under the reason, on
	// the neutral card with the danger's accent; one main way out and at
	// most one quiet one beside it.
	sp := statusCardSpec{Icon: icAlert, Ink: t.Danger, Tint: t.Danger, Title: f.Reason, Note: f.Note}
	if f.Raw != "" && strings.TrimSpace(f.Raw) != f.Reason {
		sp.Raw = f.Raw
	}
	changeModel := func() { s.runMenu = true }
	switch f.Action {
	case actRetry:
		if retry != nil {
			sp.Main, sp.MainOn, sp.MainUsable = tx("重试"), retry, true
			sp.Second, sp.SecondOn = tx("换模型"), changeModel
		} else {
			sp.Main, sp.MainOn, sp.MainUsable = tx("换模型"), changeModel, true
		}
	case actModel:
		sp.Main, sp.MainOn, sp.MainUsable = tx("换模型"), changeModel, true
		if retry != nil {
			sp.Second, sp.SecondOn = tx("重试"), retry
		}
	case actNone:
		sp.Main, sp.MainOn, sp.MainUsable = tx("换模型"), changeModel, true
	case actInstall:
		sp.Main, sp.MainUsable = tx("重新安装"), true
		sp.MainOn = func() { s.page, s.prefs.tab = PageSettings, tabRuntimes }
	case actAccount:
		sp.Main, sp.MainUsable = tx("去切换账号"), true
		sp.MainOn = func() { s.cliOpen(usageAccounts) }
	case actKey:
		// The key is what to fix, in settings; 重试 sends the message again
		// once it is, and another model is the way round it.
		sp.Main, sp.MainUsable = tx("去设置"), true
		sp.MainOn = func() { s.page, s.prefs.tab = PageSettings, tabModel }
		sp.Second, sp.SecondOn = tx("换模型"), changeModel
		if retry != nil {
			sp.Second, sp.SecondOn, sp.Third, sp.ThirdOn = tx("重试"), retry, tx("换模型"), changeModel
		}
	}
	s.statusCard(c, pal, key, sp)
}

// serviceName names the model service tasks run with, as its provider is
// known ("" when there is none): DeepSeek, not the label the user gave it.
func (s *Shell) serviceName() string {
	cr := s.defaultCred()
	if cr == nil {
		return ""
	}
	if p, ok := credentials.ProviderOf(cr.Provider); ok && p.ID != credentials.Custom {
		return p.Name
	}
	return cr.Label
}

// Keep the original reason (including a process exit status) available in
// details when the notice supplies a more useful title.
func noticeFailure(head, why string) failure {
	f := failureOf(why)
	if head != "" && f.Raw == "" {
		f.Reason, f.Raw = head, why
	}
	return f
}

// lastFailure is the turn the task stopped on: the last entry of its
// transcript, when that entry is a failure. A task with no executor says it
// in the one card at its foot, beside what happened.
func lastFailure(sess *events.Session) *failure {
	if sess == nil || len(sess.Entries) == 0 {
		return nil
	}
	e := sess.Entries[len(sess.Entries)-1]
	if e == nil || !e.IsError {
		return nil
	}
	f := noticeFailure(noticeParts(e.Text))
	return &f
}

// quietFailure is a failure inside a task something else already speaks for:
// what happened, muted, with no mark and no way out of its own. The one card
// at the task's foot carries the alarm and the way on.
func (s *Shell) quietFailure(c *ui.Context, pal *palette, key string, f failure) {
	t := c.Theme()
	if s.errFolds == nil {
		s.errFolds = map[string]bool{}
	}
	fold := s.errFolds[key]
	ui.Column(c).Key(key).Gap(2).Padding(0, 4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, f.Reason).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if f.Raw != "" {
				label := tx("详情")
				if fold {
					label = tx("收起详情")
				}
				if disclosureButton(c, label, fold).Key(key + ":fold").Clicked() {
					s.errFolds[key] = !fold
				}
			}
		})
		if fold && f.Raw != "" {
			ui.Text(c, f.Raw).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().
				Padding(4, 8).Background(pal.code)
		}
	})
}
