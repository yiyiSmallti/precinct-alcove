package bots

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type rawCronJob struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	AgentID  string          `json:"agentId"`
	Agent    string          `json:"agent"`
	Enabled  *bool           `json:"enabled"`
	State    string          `json:"state"`
	Schedule json.RawMessage `json:"schedule"`
	Cron     string          `json:"cron"`
	TZ       string          `json:"tz"`
	Timezone string          `json:"timezone"`
	Prompt   string          `json:"prompt"`
	Message  string          `json:"message"`
	Payload  *struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Prompt  string `json:"prompt"`
	} `json:"payload"`
}

type rawScheduleObj struct {
	Kind    string `json:"kind"`
	Expr    string `json:"expr"`
	Cron    string `json:"cron"`
	TZ      string `json:"tz"`
	Every   string `json:"every"`
	EveryMs int64  `json:"everyMs"`
	At      string `json:"at"`
}

// loadOpenClawSchedules reads OpenClaw cron jobs from <rootDir>/cron/jobs.json
// (and <wsDir>/cron/jobs.json if different) and converts matching jobs to
// Alcove schedule triggers.
func loadOpenClawSchedules(rootDir, wsDir, agentID string, includeUnassigned bool) ([]Trigger, []string) {
	var paths []string
	if rootDir != "" {
		if p := filepath.Join(rootDir, "cron", "jobs.json"); fileExists(p) {
			paths = append(paths, p)
		}
	}
	if wsDir != "" && wsDir != rootDir {
		if p := filepath.Join(wsDir, "cron", "jobs.json"); fileExists(p) {
			paths = append(paths, p)
		}
	}
	return loadCronFiles(paths, agentID, includeUnassigned)
}

// loadHermesSchedules reads Hermes cron jobs from <dir>/cron/jobs.json and
// converts them to Alcove schedule triggers.
func loadHermesSchedules(dir string) ([]Trigger, []string) {
	if dir == "" {
		return nil, nil
	}
	p := filepath.Join(dir, "cron", "jobs.json")
	if !fileExists(p) {
		return nil, nil
	}
	return loadCronFiles([]string{p}, "", true)
}

func loadCronFiles(paths []string, agentID string, includeUnassigned bool) ([]Trigger, []string) {
	var triggers []Trigger
	var skipped []string
	usedIDs := map[string]bool{}

	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		jobs, err := parseCronJobsJSON(raw)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("读取 %s 失败（%v）", filepath.Base(p), err))
			continue
		}
		for idx, j := range jobs {
			targetAgent := firstNonEmptyStr(j.AgentID, j.Agent)
			if agentID != "" {
				if targetAgent != "" && !strings.EqualFold(targetAgent, agentID) {
					continue
				}
				if targetAgent == "" && !includeUnassigned {
					continue
				}
			}

			label := firstNonEmptyStr(j.Name, j.ID, fmt.Sprintf("定时任务 %d", idx+1))

			// Completed one-shot jobs in Hermes are skipped.
			if strings.EqualFold(strings.TrimSpace(j.State), "completed") {
				skipped = append(skipped, fmt.Sprintf("%s（已完成的一次性任务）", label))
				continue
			}

			prompt := firstNonEmptyStr(j.Prompt, j.Message)
			if j.Payload != nil {
				prompt = firstNonEmptyStr(j.Payload.Message, j.Payload.Prompt, prompt)
				if j.Payload.Kind != "" &&
					!strings.EqualFold(j.Payload.Kind, "agentTurn") &&
					!strings.EqualFold(j.Payload.Kind, "prompt") &&
					!strings.EqualFold(j.Payload.Kind, "message") &&
					prompt == "" {
					skipped = append(skipped, fmt.Sprintf("%s（不支持的执行类型 %s）", label, j.Payload.Kind))
					continue
				}
			}

			cronExpr, tz, err := extractCronExprAndTZ(j)
			if err != nil {
				skipped = append(skipped, fmt.Sprintf("%s（%s）", label, err.Error()))
				continue
			}

			if _, err := ParseCron(cronExpr, tz); err != nil {
				// If timezone is unknown on this host, retry in local/UTC.
				if tz != "" {
					if _, err2 := ParseCron(cronExpr, ""); err2 == nil {
						tz = ""
					} else {
						skipped = append(skipped, fmt.Sprintf("%s（%v）", label, err))
						continue
					}
				} else {
					skipped = append(skipped, fmt.Sprintf("%s（%v）", label, err))
					continue
				}
			}

			paused := false
			if j.Enabled != nil && !*j.Enabled {
				paused = true
			}
			if st := strings.ToLower(strings.TrimSpace(j.State)); st == "paused" || st == "disabled" {
				paused = true
			}

			tid := UniqueBotID(firstNonEmptyStr(j.ID, j.Name, fmt.Sprintf("cron-%d", idx+1)), usedIDs)
			usedIDs[tid] = true

			card := truncateRunes(label, 80)
			if card == "" {
				card = tid
			}
			triggers = append(triggers, Trigger{
				Kind:   "schedule",
				ID:     tid,
				Cron:   cronExpr,
				TZ:     tz,
				Card:   card,
				Prompt: strings.TrimSpace(prompt),
				Paused: paused,
			})
		}
	}

	var notes []string
	if len(triggers) > 0 {
		notes = append(notes, fmt.Sprintf("已一并导入 %d 条定时任务（确认后可在「自动化」页调整或启停）", len(triggers)))
	}
	if len(skipped) > 0 {
		notes = append(notes, fmt.Sprintf("已跳过 %d 条不支持的定时任务：%s", len(skipped), strings.Join(skipped, "；")))
	}
	return triggers, notes
}

func parseCronJobsJSON(raw []byte) ([]rawCronJob, error) {
	clean := stripJSONCommentsAndTrailingCommas(raw)
	trimmed := bytesTrimSpace(clean)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []rawCronJob
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var wrap struct {
		Jobs []rawCronJob `json:"jobs"`
	}
	if err := json.Unmarshal(trimmed, &wrap); err != nil {
		return nil, err
	}
	return wrap.Jobs, nil
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func extractCronExprAndTZ(j rawCronJob) (string, string, error) {
	tz := firstNonEmptyStr(j.TZ, j.Timezone)
	if len(j.Schedule) == 0 {
		if c := strings.TrimSpace(j.Cron); c != "" {
			return normalizeCronOrInterval(c, 0, tz)
		}
		return "", "", fmt.Errorf("缺少 schedule")
	}

	// String schedule (Hermes style: "0 7 * * *" or "every 2h")
	var strSched string
	if err := json.Unmarshal(j.Schedule, &strSched); err == nil {
		return normalizeCronOrInterval(strSched, 0, tz)
	}

	// Object schedule (OpenClaw style: {kind: "cron", expr: "0 8 * * *", tz: "..."})
	var obj rawScheduleObj
	if err := json.Unmarshal(j.Schedule, &obj); err != nil {
		return "", "", fmt.Errorf("无法解析 schedule")
	}
	tz = firstNonEmptyStr(obj.TZ, tz)
	switch strings.ToLower(strings.TrimSpace(obj.Kind)) {
	case "at", "once":
		return "", "", fmt.Errorf("不支持一次性时间点定时")
	case "every", "interval":
		expr, err := intervalToCron(obj.Every, obj.EveryMs)
		return expr, tz, err
	default:
		expr := firstNonEmptyStr(obj.Expr, obj.Cron)
		if expr == "" && (obj.Every != "" || obj.EveryMs > 0) {
			c, err := intervalToCron(obj.Every, obj.EveryMs)
			return c, tz, err
		}
		if expr == "" && obj.At != "" {
			return "", "", fmt.Errorf("不支持一次性时间点定时")
		}
		return normalizeCronOrInterval(expr, 0, tz)
	}
}

func normalizeCronOrInterval(spec string, everyMs int64, tz string) (string, string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" && everyMs == 0 {
		return "", "", fmt.Errorf("空的定时表达式")
	}
	// Standard 5-field cron
	if len(strings.Fields(spec)) == 5 {
		return spec, tz, nil
	}
	// 6-field cron with leading seconds (e.g. "0 0 8 * * *") -> drop seconds if 0
	if fields := strings.Fields(spec); len(fields) == 6 && fields[0] == "0" {
		return strings.Join(fields[1:], " "), tz, nil
	}
	// ISO timestamp (one-shot)
	if _, err := time.Parse(time.RFC3339, spec); err == nil {
		return "", "", fmt.Errorf("不支持一次性时间点定时")
	}
	// Relative interval ("every 2h", "30m", etc.)
	expr, err := intervalToCron(spec, everyMs)
	if err != nil {
		return "", "", err
	}
	return expr, tz, nil
}

func intervalToCron(spec string, everyMs int64) (string, error) {
	var d time.Duration
	if everyMs > 0 {
		d = time.Duration(everyMs) * time.Millisecond
	} else {
		s := strings.ToLower(strings.TrimSpace(spec))
		s = strings.TrimSpace(strings.TrimPrefix(s, "every"))
		if strings.HasSuffix(s, "d") {
			n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
			if err != nil || n <= 0 {
				return "", fmt.Errorf("无法识别间隔 %q", spec)
			}
			d = time.Duration(n) * 24 * time.Hour
		} else {
			parsed, err := time.ParseDuration(s)
			if err != nil || parsed <= 0 {
				return "", fmt.Errorf("无法识别定时表达式 %q", spec)
			}
			d = parsed
		}
	}

	if d < MinInterval {
		return "", fmt.Errorf("间隔 %s 小于 Alcove 最短限制 15m", d)
	}
	if d%time.Minute != 0 {
		return "", fmt.Errorf("间隔 %s 无法转为分钟级 cron", d)
	}
	totalMin := int(d / time.Minute)
	if totalMin < 60 {
		if 60%totalMin == 0 {
			return fmt.Sprintf("*/%d * * * *", totalMin), nil
		}
		return "", fmt.Errorf("间隔 %s 无法精确表示为 5 段 cron", d)
	}
	if totalMin%60 == 0 {
		hours := totalMin / 60
		if hours == 1 {
			return "0 * * * *", nil
		}
		if hours < 24 && 24%hours == 0 {
			return fmt.Sprintf("0 */%d * * *", hours), nil
		}
		if hours == 24 {
			return "0 9 * * *", nil
		}
	}
	return "", fmt.Errorf("间隔 %s 无法精确表示为 5 段 cron", d)
}
