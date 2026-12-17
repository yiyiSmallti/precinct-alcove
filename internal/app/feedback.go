package app

import (
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/diag"
)

// FeedbackCategory classifies in-app feedback for GitHub issue templates/labels.
type FeedbackCategory string

const (
	FeedbackBug      FeedbackCategory = "bug"
	FeedbackFeature  FeedbackCategory = "feature"
	FeedbackQuestion FeedbackCategory = "question"
)

// FeedbackEnv holds non-sensitive environment metadata attached to feedback issues.
type FeedbackEnv struct {
	AppVersion     string
	OS             string
	Arch           string
	GoVersion      string
	DefaultRuntime string
	UpdateChannel  string
}

// FeedbackDraft is the user's in-app feedback form content.
type FeedbackDraft struct {
	Category       FeedbackCategory
	Title          string
	Description    string
	IncludeEnv     bool
	IncludeLogs    bool
	Env            FeedbackEnv
	RedactedLogs   string
	LogRedactions  int
}

// CollectFeedbackEnv gathers non-identifying runtime metadata for feedback prefill.
func (a *App) CollectFeedbackEnv(version string) FeedbackEnv {
	if strings.TrimSpace(version) == "" {
		version = a.cfg.AlcoveVersion
	}
	st, _ := a.Settings()
	rt := strings.TrimSpace(st.DefaultRuntime)
	if rt == "" {
		rt = "index"
	}
	return FeedbackEnv{
		AppVersion:     orNA(version),
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		GoVersion:      runtime.Version(),
		DefaultRuntime: rt,
		UpdateChannel:  st.EffectiveUpdateChannel(),
	}
}

// RedactedRecentLog reads the tail of logs/alcove.log and redacts secrets and home paths.
func (a *App) RedactedRecentLog(maxBytes int64) (string, int) {
	if maxBytes <= 0 {
		maxBytes = maxAppLogExcerpt
	}
	raw, err := readFileTail(a.appLogPath(), maxBytes)
	if err != nil || len(raw) == 0 {
		return "", 0
	}
	secrets, _ := a.secretValues()
	home, _ := os.UserHomeDir()
	redacted, n := diag.RedactString(string(raw), secrets, home)
	return strings.TrimSpace(redacted), n
}

func feedbackCategoryMeta(cat FeedbackCategory) (prefix, label string) {
	switch cat {
	case FeedbackFeature:
		return "[功能建议] ", "enhancement"
	case FeedbackQuestion:
		return "[使用咨询] ", "question"
	default:
		return "[问题反馈] ", "bug"
	}
}

// FormatFeedbackMarkdown renders a feedback draft into Markdown suitable for GitHub issues.
func FormatFeedbackMarkdown(d FeedbackDraft) string {
	var b strings.Builder
	b.WriteString("## 反馈内容\n\n")
	b.WriteString(strings.TrimSpace(d.Description) + "\n")

	if d.IncludeEnv {
		b.WriteString("\n## 运行环境\n\n")
		fmt.Fprintf(&b, "- Alcove 版本：`%s`\n", orNA(d.Env.AppVersion))
		fmt.Fprintf(&b, "- 系统：`%s/%s`\n", orNA(d.Env.OS), orNA(d.Env.Arch))
		fmt.Fprintf(&b, "- Go 版本：`%s`\n", orNA(d.Env.GoVersion))
		if d.Env.DefaultRuntime != "" {
			fmt.Fprintf(&b, "- 默认执行者：`%s`\n", d.Env.DefaultRuntime)
		}
		if d.Env.UpdateChannel != "" {
			fmt.Fprintf(&b, "- 更新渠道：`%s`\n", d.Env.UpdateChannel)
		}
	}

	if d.IncludeLogs && strings.TrimSpace(d.RedactedLogs) != "" {
		fmt.Fprintf(&b, "\n## 近期日志（已脱敏 %d 处）\n\n```text\n", d.LogRedactions)
		b.WriteString(strings.TrimSpace(d.RedactedLogs))
		b.WriteString("\n```\n")
	}
	return b.String()
}

// BuildFeedbackIssueURL builds a prefilled GitHub new-issue URL for in-app feedback.
func BuildFeedbackIssueURL(repo string, d FeedbackDraft) (string, bool) {
	if strings.TrimSpace(repo) == "" {
		repo = DefaultIssueRepo
	}
	prefix, label := feedbackCategoryMeta(d.Category)
	rawTitle := strings.TrimSpace(d.Title)
	if rawTitle == "" {
		rawTitle = feedbackFirstLine(d.Description)
	}
	title := prefix + truncateRunes(firstNonEmpty(rawTitle, "来自 Alcove 的反馈"), 80)
	body := FormatFeedbackMarkdown(d)
	truncated := false
	if len(body) > maxIssueURLBody {
		truncated = true
		body = truncateUTF8Bytes(body, maxIssueURLBody-120) +
			"\n```\n\n> 注：内容超出链接长度限制，可在应用内点击「复制内容」后粘贴到此处。\n"
	}
	q := url.Values{}
	q.Set("title", title)
	q.Set("labels", label)
	q.Set("body", body)
	return "https://github.com/" + strings.Trim(repo, "/") + "/issues/new?" + q.Encode(), truncated
}

func feedbackFirstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}
