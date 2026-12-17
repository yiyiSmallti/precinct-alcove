package app

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	limitCause    = regexp.MustCompile(`(?i)usage[ _-]?limit|rate[ _-]?limit|too many requests|quota exceeded|用量上限|用量限额|配额|限流|\b429\b`)
	networkCause  = regexp.MustCompile(`(?i)enetunreach|ehostunreach|econnreset|econnrefused|eai_again|enotfound|etimedout|fetch failed|socket hang up|network (?:error|is unreachable|connection)|connection reset|网络连接中断|断网`)
	absoluteReset = regexp.MustCompile(`(?i)(?:resets?(?:[ _-]?at)?(?:_?ms)?|retry[ _-]?at|重置时间)\s*["':= ]*([0-9]{4}-[0-9T:+.Z-]+|[0-9]{10,13})`)
	relativeReset = regexp.MustCompile(`(?i)(?:retry[ _-]?after|resets?[ _-]?in|try again in|retry in)(?:[ _-]?(seconds?|ms))?\s*["':= ]*([0-9]+)\s*(milliseconds?|ms|seconds?|secs?|s|minutes?|min|m|hours?|h)?\b`)
)

// TurnFailure accepts only protocol turn/end errors. Model output, tool
// results and old log text must never arm a timer.
func TurnFailure(params json.RawMessage, now time.Time) (reset time.Time, network bool) {
	var frame struct {
		Event struct {
			Type string
			Data struct{ Reason json.RawMessage }
		}
	}
	if json.Unmarshal(params, &frame) != nil || frame.Event.Type != "turn/end" {
		return
	}
	raw := frame.Event.Data.Reason
	var reason struct {
		Kind    string
		Message string
		Error   struct{ Message string }
	}
	if json.Unmarshal(raw, &reason) != nil || reason.Kind != "error" {
		return
	}
	text := string(raw) + " " + reason.Message + " " + reason.Error.Message
	if !limitCause.MatchString(text) {
		return time.Time{}, networkCause.MatchString(text)
	}
	if match := absoluteReset.FindStringSubmatch(text); match != nil {
		if epoch, err := strconv.ParseInt(match[1], 10, 64); err == nil {
			if epoch > 1e12 {
				reset = time.UnixMilli(epoch)
			} else {
				reset = time.Unix(epoch, 0)
			}
		} else {
			reset, _ = time.Parse(time.RFC3339, match[1])
		}
	} else if match := relativeReset.FindStringSubmatch(text); match != nil {
		unit := time.Second
		switch u := strings.ToLower(match[1] + match[3]); {
		case u == "ms" || strings.HasPrefix(u, "milli"):
			unit = time.Millisecond
		case strings.HasPrefix(u, "m"):
			unit = time.Minute
		case strings.HasPrefix(u, "h"):
			unit = time.Hour
		}
		if n, err := strconv.ParseInt(match[2], 10, 64); err == nil && n > 0 && n <= int64(366*24*time.Hour/unit) {
			reset = now.Add(time.Duration(n) * unit)
		}
	}
	if !reset.After(now) || reset.After(now.Add(366*24*time.Hour)) {
		return time.Time{}, false
	}
	return reset.Round(0), false
}
