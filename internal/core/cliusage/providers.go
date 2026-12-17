package cliusage

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Only Claude and Codex support changing executor credentials. All other
// entries are read-only meters. Never take a credential destination from disk.
var endpoints = map[string]string{
	"Gemini":      "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota",
	"Grok":        "https://cli-chat-proxy.grok.com/v1/billing?format=credits",
	"Z.ai":        "https://api.z.ai/api/monitor/usage/quota/limit",
	"智谱":          "https://open.bigmodel.cn/api/monitor/usage/quota/limit",
	Claude:        "https://api.anthropic.com/api/oauth/usage",
	Codex:         "https://chatgpt.com/backend-api/wham/usage",
	"Copilot":     "https://api.github.com/copilot_internal/user",
	"Kimi":        "https://api.kimi.com/coding/v1/usages",
	"OpenCode Go": "https://opencode.ai/zen/go/v1/usage",
	"MiniMax":     "https://platform.minimax.io/v1/api/openplatform/coding_plan/remains",
	"MiniMax 国内":  "https://www.minimaxi.com/v1/api/openplatform/coding_plan/remains",
	"DeepSeek":    "https://api.deepseek.com/user/balance",
}

func MeterProviders() []string {
	return []string{"Gemini", "Grok", "Z.ai", "智谱", "Copilot", "Kimi", "OpenCode Go", "MiniMax", "MiniMax 国内", "DeepSeek"}
}

func resetDate(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	t, _ := time.Parse(time.DateOnly, raw)
	return t
}

// Several subscription APIs encode the same numeric fields as either
// numbers or decimal strings. Keep absent and invalid fields distinct from 0.
type meterFields map[string]json.RawMessage

func (m meterFields) number(k string) (float64, bool) {
	raw := m[k]
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	v, err := n.Float64()
	return v, err == nil
}
func (m meterFields) text(keys ...string) string {
	for _, k := range keys {
		var s string
		if json.Unmarshal(m[k], &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

func parseMeters(provider string, data []byte, now time.Time) Reading {
	var r Reading
	add := func(name string, used float64, reset time.Time) {
		r.Windows = append(r.Windows, Window{Label: name, Used: min(100, max(0, used)), Reset: reset})
	}
	switch provider {
	case "Gemini":
		var res struct{ Buckets []meterFields }
		if json.Unmarshal(data, &res) != nil && json.Unmarshal(data, &res.Buckets) != nil {
			break
		}
		seen := map[Window]bool{}
		for _, row := range res.Buckets {
			id := row.text("modelId")
			if n, ok := row.number("remainingFraction"); ok && id != "" {
				w := Window{Label: id, Used: min(100, max(0, 100*(1-n))), Reset: resetDate(row.text("resetTime"))}
				if !seen[w] {
					r.Windows = append(r.Windows, w)
					seen[w] = true
				}
			}
		}
	case "Grok":
		var row meterFields
		if json.Unmarshal(data, &row) != nil {
			break
		}
		if conf := row["config"]; conf != nil {
			row = nil
			if json.Unmarshal(conf, &row) != nil {
				break
			}
		}
		var period, limit, used meterFields
		_ = json.Unmarshal(row["currentPeriod"], &period)
		reset := resetDate(period.text("end"))
		if reset.IsZero() {
			reset = resetDate(row.text("billingPeriodEnd"))
		}
		if percent, ok := row.number("creditUsagePercent"); ok {
			add("7 天", percent, reset)
		}
		_ = json.Unmarshal(row["monthlyLimit"], &limit)
		_ = json.Unmarshal(row["used"], &used)
		ceiling, _ := limit.number("val")
		if v, ok := used.number("val"); ok && ceiling > 0 {
			add("月度", 100*v/ceiling, reset)
		}
	case "智谱", "Z.ai":
		var res struct {
			Data struct{ Limits []meterFields }
		}
		if json.Unmarshal(data, &res) != nil {
			break
		}
		for _, row := range res.Data.Limits {
			typ := row.text("type")
			if typ != "TOKENS_LIMIT" && typ != "CREDIT_LIMIT" && typ != "TIME_LIMIT" {
				continue
			}
			unit, _ := row.number("unit")
			count, _ := row.number("number")
			mins := map[float64]float64{1: 1440, 3: 60, 5: 1, 6: 10080}[unit] * count
			label := ""
			switch {
			case mins == 300:
				label = "5 小时"
			case mins == 10080:
				label = "7 天"
			case typ == "TIME_LIMIT" && mins == 1:
				label = "月度"
			default:
				continue
			}
			percent, ok := row.number("percentage")
			if total, _ := row.number("usage"); total > 0 {
				if v, has := row.number("currentValue"); has {
					percent, ok = 100*v/total, true
				} else if left, has := row.number("remaining"); has {
					percent, ok = 100*(1-left/total), true
				}
			}
			var reset time.Time
			if ms, _ := row.number("nextResetTime"); ms > 0 {
				reset = time.UnixMilli(int64(ms))
				if mins == 300 && reset.After(now.Add(301*time.Minute)) {
					reset = time.Time{}
				}
			}
			if ok {
				add(label, percent, reset)
			}
		}
	case "DeepSeek":
		var res struct {
			Rows []meterFields `json:"balance_infos"`
		}
		if json.Unmarshal(data, &res) != nil {
			break
		}
		var lines []string
		for _, row := range res.Rows {
			code := row.text("currency")
			if v, ok := row.number("total_balance"); ok && (code == "USD" || code == "CNY") {
				lines = append(lines, fmt.Sprintf("余额 %.4f %s", v, code))
			}
		}
		r.Balance = strings.Join(lines, " · ")
	case "Copilot":
		var res struct {
			Quota map[string]meterFields `json:"quota_snapshots"`
			UTC   string                 `json:"quota_reset_date_utc"`
			Date  string                 `json:"quota_reset_date"`
		}
		if json.Unmarshal(data, &res) != nil {
			break
		}
		if res.UTC == "" {
			res.UTC = res.Date
		}
		reset := resetDate(res.UTC)
		for _, b := range [][2]string{{"premium_interactions", "高级请求"}, {"chat", "聊天"}, {"completions", "补全"}} {
			row := res.Quota[b[0]]
			if string(row["unlimited"]) == "true" {
				if b[0] == "premium_interactions" && string(row["has_quota"]) == "false" {
					add(b[1], 100, reset)
				} else {
					add(b[1]+"（不限量）", 0, reset)
				}
				continue
			}
			n, has := row.number("entitlement")
			if has && n <= 0 {
				continue
			}
			if v, ok := row.number("percent_remaining"); ok {
				add(b[1], 100-v, reset)
			} else if left, ok := row.number("remaining"); ok && n > 0 {
				add(b[1], 100*(1-left/n), reset)
			}
		}
	case "OpenCode Go":
		var res struct{ Usage map[string]meterFields }
		if json.Unmarshal(data, &res) != nil {
			break
		}
		for _, b := range [][2]string{{"rolling", "5 小时"}, {"weekly", "7 天"}, {"monthly", "月度"}} {
			row := res.Usage[b[0]]
			if n, ok := row.number("percent"); ok {
				add(b[1], n, resetDate(row.text("resetsAt")))
			}
		}
	case "Kimi":
		var res struct {
			Usage  meterFields
			Limits []struct{ Detail, Window meterFields }
			Usages map[string]meterFields
		}
		if json.Unmarshal(data, &res) != nil {
			break
		}
		detail := func(name string, row meterFields) {
			limit, _ := row.number("limit")
			used, ok := row.number("used")
			if !ok {
				left, has := row.number("remaining")
				if !has {
					return
				}
				used = limit - left
			}
			if limit > 0 {
				add(name, 100*used/limit, resetDate(row.text("resetTime", "resetAt")))
			}
		}
		for _, item := range res.Limits {
			label := "5 小时"
			if n, ok := item.Window.number("duration"); ok {
				unit := strings.ToUpper(item.Window.text("timeUnit"))
				switch {
				case strings.Contains(unit, "HOUR"):
					n *= 60
				case strings.Contains(unit, "DAY"):
					n *= 1440
				case strings.Contains(unit, "SECOND"):
					n /= 60
				}
				label = fmt.Sprintf("%g 分钟", n)
				if int(n)%60 == 0 {
					label = fmt.Sprintf("%g 小时", n/60)
				}
			}
			detail(label, item.Detail)
		}
		detail("7 天", res.Usage)
		month := res.Usages["limit_month_total"]
		if n, ok := month.number("used_ratio"); ok {
			add("月度", n*100, resetDate(month.text("reset_time")))
		}
	case "MiniMax", "MiniMax 国内":
		var res struct {
			Rows []meterFields `json:"model_remains"`
		}
		if json.Unmarshal(data, &res) != nil {
			break
		}
		for _, row := range res.Rows {
			name := row.text("model_name")
			end, _ := row.number("end_time")
			if left, ok := row.number("current_interval_remaining_percent"); ok && end > 0 {
				add(name+" · 5 小时", 100-left, time.UnixMilli(int64(end)))
			}
			if left, ok := row.number("current_weekly_remaining_percent"); ok {
				var reset time.Time
				if ms, ok := row.number("weekly_remains_time"); ok {
					reset = now.Add(time.Duration(ms) * time.Millisecond)
				}
				add(name+" · 7 天", 100-left, reset)
			}
		}
	}
	if len(r.Windows) == 0 && r.Balance == "" {
		return Reading{Problem: "服务未提供有效的额度或余额"}
	}
	r.At = now
	return r
}
