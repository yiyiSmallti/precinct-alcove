package cliusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Window struct {
	Label  string
	Used   float64
	Reset  time.Time
	Scoped bool
}

type Reading struct {
	Windows []Window
	At      time.Time
	Problem string
	// Offline is a Problem of the network: the login itself may be fine.
	Offline bool
	Balance string
}

// No unknown reset is treated as a reset in the past.
func (r Reading) Exhausted(now time.Time) (bool, time.Time) {
	full, unknown := false, false
	var last time.Time
	for _, w := range r.Windows {
		if w.Scoped || w.Used < 100 || !w.Reset.IsZero() && !w.Reset.After(now) {
			continue
		}
		full = true
		if w.Reset.IsZero() {
			unknown = true
		}
		if w.Reset.After(last) {
			last = w.Reset
		}
	}
	if unknown {
		return full, time.Time{}
	}
	return full, last
}

func (c Config) Alternative(a Account, readings map[string]Reading, now time.Time) string {
	if !c.AutoSwitch || !c.IsActive(a) {
		return ""
	}
	for _, other := range c.Accounts {
		if other.Provider != a.Provider || other.ID == a.ID {
			continue
		}
		r := readings[other.ID]
		if r.Problem != "" || r.At.Before(now.Add(-5*time.Minute)) {
			continue
		}
		usable := false
		for _, w := range r.Windows {
			if w.Scoped {
				continue
			}
			if w.Used >= 100 || !w.Reset.IsZero() && !w.Reset.After(now) {
				usable = false
				break
			}
			usable = true
		}
		if usable {
			return other.ID
		}
	}
	return ""
}

func (s *Store) Quota(ctx context.Context, a Account) Reading {
	if a.IsSystem() {
		auth, err := ReadLocalAuth(a.Provider)
		if err != nil {
			return Reading{Problem: err.Error()}
		}
		if auth.Expired(time.Now(), 0) {
			return Reading{Problem: "本机登录已过期，请运行一次 CLI 后再刷新"}
		}
		if auth.AccountID != "" {
			a.AccountID = auth.AccountID
		}
		return query(ctx, s.transport(), a, auth.AccessToken)
	}
	token, err := s.Token(a)
	if err != nil {
		return Reading{Problem: err.Error(), Offline: errors.Is(err, errRefreshOffline)}
	}
	return query(ctx, s.transport(), a, token)
}

func query(ctx context.Context, tr http.RoundTripper, a Account, token string) Reading {
	url, ok := endpoints[a.Provider]
	if !ok {
		return Reading{Problem: "未知服务"}
	}
	method := http.MethodGet
	var body io.Reader
	if a.Provider == "Gemini" {
		method = http.MethodPost
		payload, _ := json.Marshal(map[string]string{"project": a.AccountID})
		body = strings.NewReader(string(payload))
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return Reading{Problem: "无法创建额度请求"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	switch a.Provider {
	case "Gemini":
		req.Header.Set("Content-Type", "application/json")
	case "Grok":
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	case "Z.ai", "智谱":
		req.Header.Set("Authorization", token)
	}
	if a.Provider == Codex {
		req.Header.Set("ChatGPT-Account-Id", a.AccountID)
		req.Header.Set("OpenAI-Beta", "codex-1")
	} else if a.Provider == Claude {
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
		req.Header.Set("User-Agent", "claude-code/2.1.0")
	}
	client := http.Client{Timeout: 10 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return Reading{Problem: "额度查询失败，请检查网络", Offline: true}
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return Reading{Problem: "请检查令牌、账号和权限"}
		}
		return Reading{Problem: fmt.Sprintf("无法读取额度（HTTP %d）", res.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return Reading{Problem: "无法读取额度"}
	}
	now := time.Now()
	if a.Provider != Claude && a.Provider != Codex {
		return parseMeters(a.Provider, data, now)
	}
	windows, err := parseWindows(a.Provider, data, now)
	if err != nil || len(windows) == 0 {
		return Reading{Problem: "服务未提供有效的额度窗口"}
	}
	return Reading{At: now, Windows: windows}
}

type codexWindow struct {
	Used    *float64 `json:"used_percent"`
	Seconds int64    `json:"limit_window_seconds"`
	Reset   int64    `json:"reset_at"`
	After   int64    `json:"reset_after_seconds"`
}

func parseWindows(provider string, data []byte, now time.Time) ([]Window, error) {
	var out []Window
	if provider == Codex {
		var res struct {
			Rate struct {
				First  codexWindow `json:"primary_window"`
				Second codexWindow `json:"secondary_window"`
			} `json:"rate_limit"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, err
		}
		for i, w := range []codexWindow{res.Rate.First, res.Rate.Second} {
			if w.Used == nil || *w.Used < 0 {
				continue
			}
			label := []string{"主窗口", "次窗口"}[i]
			switch {
			case w.Seconds > 0 && w.Seconds%86400 == 0:
				label = fmt.Sprintf("%d 天", w.Seconds/86400)
			case w.Seconds > 0 && w.Seconds%3600 == 0:
				label = fmt.Sprintf("%d 小时", w.Seconds/3600)
			case w.Seconds > 0:
				label = fmt.Sprintf("%d 分钟", w.Seconds/60)
			}
			var reset time.Time
			if w.Reset > 0 {
				reset = time.Unix(w.Reset, 0)
			} else if w.After > 0 {
				reset = now.Add(time.Duration(w.After) * time.Second)
			}
			out = append(out, Window{label, *w.Used, reset, false})
		}
	} else if provider == Claude {
		var res map[string]json.RawMessage
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, err
		}
		for _, item := range []struct{ key, label string }{
			{"five_hour", "5 小时"}, {"seven_day", "7 天"}, {"seven_day_opus", "Opus 周"}, {"seven_day_sonnet", "Sonnet 周"}, {"seven_day_fable", "Fable 周"}, {"fable_weekly", "Fable 周"}, {"fable_seven_day", "Fable 周"},
		} {
			var w struct {
				Used  *float64 `json:"utilization"`
				Reset string   `json:"resets_at"`
			}
			if json.Unmarshal(res[item.key], &w) != nil || w.Used == nil || *w.Used < 0 {
				continue
			}
			reset, _ := time.Parse(time.RFC3339, w.Reset)
			out = append(out, Window{item.label, *w.Used, reset, strings.HasSuffix(item.label, "周")})
		}
	} else {
		return nil, errors.New("未知服务")
	}
	return out, nil
}

var (
	claudeHitLimit = regexp.MustCompile(`(?i)you(?:'|\x{2019})ve hit your (?:[\w-]+ )*limit\b`)
	claudeLegacy   = regexp.MustCompile(`(?i)claude ai usage limit reached\|\d{9,11}`)
)

// LimitError recognizes the CLI's own limit lines, including Claude Code's
// "You've hit your session limit · resets 3pm" (also with a curly apostrophe)
// and older "Claude AI usage limit reached|<epoch>" lines, plus Codex's
// "You’ve hit your usage limit.".
func LimitError(message string) bool {
	if claudeHitLimit.MatchString(message) || claudeLegacy.MatchString(message) {
		return true
	}
	text := strings.ToLower(message)
	for _, phrase := range []string{"usage limit", "rate limit", "rate_limit", "usage_limit", "quota exceeded", "claude ai usage", "额度已用完", "已达用量上限"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// NextReset is the earliest future window reset the reading knows, used to
// keep a limit-interrupted task waiting even while the service still reports
// a reading just below 100%.
func (r Reading) NextReset(now time.Time) time.Time {
	var next time.Time
	for _, w := range r.Windows {
		if w.Scoped || !w.Reset.After(now) {
			continue
		}
		if next.IsZero() || w.Reset.Before(next) {
			next = w.Reset
		}
	}
	return next
}
