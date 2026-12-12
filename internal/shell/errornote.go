package shell

// 出错：一句中文说清为什么，一个主动作（重试 / 换模型 / 重新安装），英文原始
// 错误收进「详情」。(queue-r5-states 2)

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// failAction is the one way out an error offers.
type failAction uint8

const (
	actRetry   failAction = iota // send the turn on again
	actModel                     // switch the model from the chip
	actInstall                   // where executors are installed
	actNone                      // nothing to do about it here
)

// failure is what a failed turn or a failed send amounts to, in words a user
// can act on: why, the action that answers it, and the service's own words,
// kept for 详情.
type failure struct {
	Reason string
	Action failAction
	Raw    string // the raw error, "" when Reason says it all
}

// failureOf names a failure and what to do about it. The service's own text
// (usually English) is kept as Raw and never stands on its own.
func failureOf(raw string) failure {
	low := strings.ToLower(raw)
	known := func(reason string, action failAction) failure {
		return failure{Reason: reason, Action: action, Raw: strings.TrimSpace(raw)}
	}
	switch {
	case containsAny(low, "529", "503", "overloaded", "service unavailable"):
		return known("模型服务现在很忙，这一轮没跑完", actRetry)
	case containsAny(low, "429", "rate limit", "rate_limit", "too many requests"):
		return known("请求太频繁，被模型服务限流了", actRetry)
	case containsAny(low, "401", "403", "invalid api key", "invalid_api_key", "unauthorized", "authentication"):
		return known("模型服务不认这个 key", actModel)
	case containsAny(low, "context length", "context_length", "context window", "too long", "maximum context"):
		return known("对话超出了这个模型的上下文上限", actNone)
	case containsAny(low, "econnrefused", "enotfound", "etimedout", "timeout", "timed out", "fetch failed", "socket hang up", "connection refused"):
		return known("连不上模型服务", actRetry)
	case strings.Contains(raw, "未安装") || strings.Contains(raw, "未就绪"):
		return failure{Reason: raw, Action: actInstall}
	}
	// Nothing known: the message itself is the reason, in one line.
	return failure{Reason: oneLine(raw), Action: actRetry}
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
	if s.errFolds == nil {
		s.errFolds = map[string]bool{}
	}
	fold := s.errFolds[key]
	cardBox(c, pal, cardPlain).Key(key).Gap(4).Padding(10, 12).
		Border(1, t.Danger.Alpha(0.28)).Background(t.Danger.Alpha(0.06)).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Icon(c, icAlert).Size(13, 13).TextColor(t.Danger).Shrink(0)
			ui.Text(c, f.Reason).FontSize(12.5).TextColor(t.Text).Selectable().Grow(1).MinWidth(0)
			switch f.Action {
			case actRetry:
				if retry != nil && smallButton(c, btnSecondary, "重试").Key(key+":retry").Clicked() {
					retry()
				}
			case actModel:
				if smallButton(c, btnSecondary, "换模型").Key(key + ":model").Clicked() {
					s.runMenu = true
				}
			case actInstall:
				if smallButton(c, btnSecondary, "重新安装").Key(key + ":install").Clicked() {
					s.page, s.prefs.tab = PageSettings, tabRuntimes
				}
			}
		})
		if f.Raw != "" && strings.TrimSpace(f.Raw) != f.Reason {
			label := "详情"
			if fold {
				label = "收起详情"
			}
			row := ui.Row(c).Key(key+":fold").Height(22).Gap(4).Padding(0, 2).Radius(6).AlignItems(ui.Center).
				Label(label).Cursor(ui.CursorPointer).Focusable().Transition(fade)
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				ic := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
				target := float32(-90)
				if fold {
					target = 0
				}
				ic.Rotate(ic.AnimateTo("err", target, ui.Snappy))
				ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine()
			})
			if row.Clicked() {
				s.errFolds[key] = !fold
			}
			if fold {
				ui.Text(c, f.Raw).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().
					Padding(6, 8).Radius(6).Background(pal.code)
			}
		}
	})
}
