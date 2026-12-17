package app

import (
	"fmt"
	"runtime"
	"strings"
)

// FeedbackCategory is what a piece of feedback is about.
type FeedbackCategory string

const (
	FeedbackBug      FeedbackCategory = "bug"
	FeedbackFeature  FeedbackCategory = "feature"
	FeedbackQuestion FeedbackCategory = "question"
)

// FeedbackEnv is what a feedback issue says of the installation.
type FeedbackEnv struct {
	Version, OS, Arch, Runtime, Channel string
}

// Feedback is the feedback form.
type Feedback struct {
	Category    FeedbackCategory
	Title       string
	Description string
	Env         *FeedbackEnv // nil when the user leaves it out
	Log         string       // the redacted log, "" when the user leaves it out
}

// FeedbackEnv is this installation as feedback describes it.
func (a *App) FeedbackEnv(version string, st Settings) FeedbackEnv {
	return FeedbackEnv{Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH,
		Runtime: st.RuntimeFor(""), Channel: st.EffectiveUpdateChannel()}
}

// FeedbackLog is the recent log, redacted for a public issue, and how many
// things were taken out. An error means it could not be redacted: there is
// no text then.
func (a *App) FeedbackLog() (string, int, error) { return a.recentLog() }

// Issue writes the form as a GitHub issue.
func (f Feedback) Issue() Issue {
	prefix, label := "[问题] ", "bug"
	switch f.Category {
	case FeedbackFeature:
		prefix, label = "[建议] ", "enhancement"
	case FeedbackQuestion:
		prefix, label = "[咨询] ", "question"
	}
	desc := strings.TrimSpace(f.Description)
	title := strings.TrimSpace(f.Title)
	if title == "" {
		title, _, _ = strings.Cut(desc, "\n")
	}
	var b strings.Builder
	b.WriteString(desc + "\n")
	if e := f.Env; e != nil {
		b.WriteString("\n## 运行环境\n\n")
		if e.Version != "" {
			fmt.Fprintf(&b, "- Alcove 版本：%s\n", e.Version)
		}
		fmt.Fprintf(&b, "- 系统：%s/%s\n- 默认执行者：%s\n- 更新渠道：%s\n", e.OS, e.Arch, e.Runtime, e.Channel)
	}
	if f.Log != "" {
		b.WriteString("\n## 运行日志（已脱敏）\n\n" + fenced(f.Log))
	}
	return Issue{Title: prefix + truncateRunes(title, 80), Labels: label, Body: b.String()}
}
