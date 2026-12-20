package app

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no zone database for "resets 3pm (Europe/Paris)"
)

// maxResetWait is the longest reset time worth waiting for.
const maxResetWait = 31 * 24 * time.Hour

const (
	resetAt  = `(?:resets?(?:[ _-]?(?:at|on))?(?:[ _-]?ms)?|retry[ _-]?at|again[ _-]?(?:at|on)|limit reached\||重置时间(?:为|是)?)`
	resetSep = `[\s"'\\:=：]*`
)

var (
	limitCause   = regexp.MustCompile(`(?i)usage[ _-]?limit|rate[ _-]?limit|session limit|weekly limit|\blimit reached(?:\||\W+resets?\b)|\b(?:hour|day|daily|weekly|monthly) limit reached\b|hit your [a-z0-9 -]*limit|too many requests|quota exceeded|用量上限|用量限额|配额|限流|\b429\b`)
	networkCause = regexp.MustCompile(`(?i)enetunreach|ehostunreach|econnreset|econnrefused|eai_again|enotfound|etimedout|fetch failed|socket hang up|network (?:error|is unreachable|connection)|connection reset|网络连接中断|断网`)

	epochReset = regexp.MustCompile(`(?i)` + resetAt + resetSep + `([0-9]{10}|[0-9]{13})\b`)
	isoReset   = regexp.MustCompile(`(?i)` + resetAt + resetSep + `([0-9]{4}-[0-9]{2}-[0-9]{2})[T ]([0-9]{2}:[0-9]{2})(:[0-9]{2})?(?:\.[0-9]+)?\s*(Z|UTC|[+-][0-9]{2}:?[0-9]{2})?`)
	// weekday, month, day, year, hour, minute, am/pm, zone in brackets, zone
	clockReset = regexp.MustCompile(`(?i)` + resetAt + resetSep +
		`(?:(mon|tue|wed|thu|fri|sat|sun)[a-z]*\.?,?\s+(?:at\s+)?)?` +
		`(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?\s+([0-9]{1,2})(?:st|nd|rd|th)?(?:,?\s+([0-9]{4}))?,?\s+(?:at\s+)?)?` +
		`([0-9]{1,2})(?::([0-9]{2}))?(?::[0-9]{2})?(?:\s*([ap])\.?m\b\.?)?(?:\s*\(([a-z0-9_+/-]+)\)|\s*(?-i:([A-Z]{1,5}))\b)?`)
	delayReset = regexp.MustCompile(`(?i)(resets?[ _-]?(?:in|after)|retry[ _-]?in|retry[ _-]?after|again[ _-]?in)(?:[ _-]?(milliseconds|millis|ms|seconds|secs|minutes|mins|hours|days)\b)?[\s"'\\:=]*(?:about |approximately |~)?`)
	delayPart  = regexp.MustCompile(`(?i)^[\s,]*(?:and\s+)?([0-9]+(?:\.[0-9]+)?)\s*(天|小时|分钟|分|秒|[a-z]*)`)
	delayHan   = regexp.MustCompile(`((?:[0-9]+\s*(?:天|小时|分钟|分|秒)\s*)+)之?后\s*(?:重置|重试|再试|恢复)`)
)

// TurnFailure accepts only protocol turn/end errors. Model output, tool
// results and old log text must never arm a timer. A limit whose reset time
// is missing or not understood gives no reset: a guess could be far too soon.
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
	text := string(raw) + "\n" + reason.Message + "\n" + reason.Error.Message
	if !limitCause.MatchString(text) {
		return time.Time{}, networkCause.MatchString(text)
	}
	return resetTime(text, now), false
}

// resetTime is the latest future reset text names: with several limits in
// one message, an earlier one would only run into the other again.
func resetTime(text string, now time.Time) (latest time.Time) {
	note := func(at time.Time) {
		if at.After(now) && !at.After(now.Add(maxResetWait)) && at.After(latest) {
			latest = at.Round(0)
		}
	}
	for _, m := range epochReset.FindAllStringSubmatch(text, -1) {
		if n, _ := strconv.ParseInt(m[1], 10, 64); n > 1e12 {
			note(time.UnixMilli(n))
		} else {
			note(time.Unix(n, 0))
		}
	}
	for _, m := range isoReset.FindAllStringSubmatch(text, -1) {
		seconds := m[3]
		if seconds == "" {
			seconds = ":00"
		}
		stamp, zone := m[1]+" "+m[2]+seconds, strings.ReplaceAll(m[4], ":", "")
		switch {
		case zone == "":
			if at, err := time.ParseInLocation("2006-01-02 15:04:05", stamp, now.Location()); err == nil {
				note(at)
			}
		case strings.EqualFold(zone, "Z"), strings.EqualFold(zone, "UTC"):
			zone = "+0000"
			fallthrough
		default:
			if at, err := time.Parse("2006-01-02 15:04:05-0700", stamp+zone); err == nil {
				note(at)
			}
		}
	}
	for _, m := range clockReset.FindAllStringSubmatch(text, -1) {
		note(clockTime(m, now))
	}
	for _, at := range delayReset.FindAllStringSubmatchIndex(text, -1) {
		unit := ""
		if at[4] >= 0 {
			unit = text[at[4]:at[5]]
		} else if strings.HasSuffix(strings.ToLower(text[at[2]:at[3]]), "after") && strings.HasPrefix(strings.ToLower(text[at[2]:at[3]]), "retry") {
			unit = "s" // the HTTP header counts seconds
		}
		note(now.Add(delayOf(text[at[1]:], unit)))
	}
	for _, m := range delayHan.FindAllStringSubmatch(text, -1) {
		note(now.Add(delayOf(m[1], "")))
	}
	return latest
}

// delayOf sums "3 days 4 hours 5 minutes" at the head of text. A number
// without a unit counts in bare, and is not a delay when bare is "".
func delayOf(text, bare string) (sum time.Duration) {
	for first := true; ; first = false {
		m := delayPart.FindStringSubmatch(text)
		if m == nil {
			return sum
		}
		word := m[2]
		if word == "" && first {
			word = bare
		}
		unit := delayUnit(word)
		n, err := strconv.ParseFloat(m[1], 64)
		if unit == 0 || err != nil || n > float64(maxResetWait/unit) {
			if first {
				return 0
			}
			return sum
		}
		sum += time.Duration(n * float64(unit))
		if m[2] == "" {
			return sum
		}
		text = text[len(m[0]):]
	}
}

func delayUnit(word string) time.Duration {
	switch strings.ToLower(word) {
	case "ms", "millis", "millisecond", "milliseconds":
		return time.Millisecond
	case "s", "sec", "secs", "second", "seconds", "秒":
		return time.Second
	case "m", "min", "mins", "minute", "minutes", "分", "分钟":
		return time.Minute
	case "h", "hr", "hrs", "hour", "hours", "小时":
		return time.Hour
	case "d", "day", "days", "天":
		return 24 * time.Hour
	case "w", "week", "weeks":
		return 7 * 24 * time.Hour
	}
	return 0
}

// clockTime is the moment a clockReset match names, zero when it names none.
func clockTime(m []string, now time.Time) time.Time {
	weekday, month, year, half := strings.ToLower(m[1]), strings.ToLower(m[2]), m[4], strings.ToLower(m[7])
	hour, _ := strconv.Atoi(m[5])
	minute, _ := strconv.Atoi(m[6])
	if m[6] == "" && half == "" || minute > 59 || hour > 23 || half != "" && (hour < 1 || hour > 12) {
		return time.Time{}
	}
	if half != "" {
		hour %= 12
		if half == "p" {
			hour += 12
		}
	}
	loc := now.Location()
	if zone := m[8] + m[9]; zone != "" {
		switch strings.ToUpper(zone) {
		case "UTC", "GMT", "Z":
			loc = time.UTC
		default:
			// An abbreviation such as PST or CST is not a zone to trust.
			if !strings.Contains(zone, "/") {
				return time.Time{}
			}
			var err error
			if loc, err = time.LoadLocation(zone); err != nil {
				return time.Time{}
			}
		}
	}
	here := now.In(loc)
	if month != "" {
		day, _ := strconv.Atoi(m[3])
		mon, err := time.Parse("Jan", strings.ToUpper(month[:1])+month[1:])
		if err != nil {
			return time.Time{}
		}
		y := here.Year()
		if year != "" {
			y, _ = strconv.Atoi(year)
		}
		at := time.Date(y, mon.Month(), day, hour, minute, 0, 0, loc)
		if year == "" && at.Before(now.Add(-maxResetWait)) {
			at = at.AddDate(1, 0, 0)
		}
		return at
	}
	at := time.Date(here.Year(), here.Month(), here.Day(), hour, minute, 0, 0, loc)
	if weekday != "" {
		for strings.ToLower(at.Weekday().String()[:3]) != weekday {
			at = at.AddDate(0, 0, 1)
		}
		if !at.After(now) {
			at = at.AddDate(0, 0, 7)
		}
		return at
	}
	if !at.After(now) {
		// The words drop the seconds: a minute just gone is this reset,
		// not tomorrow's.
		if now.Sub(at) < 2*time.Minute {
			return now.Add(time.Minute)
		}
		at = at.AddDate(0, 0, 1)
	}
	return at
}
