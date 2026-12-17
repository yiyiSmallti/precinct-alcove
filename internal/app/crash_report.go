package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/diag"
)

// DefaultIssueRepo is the GitHub repository targeted by prefilled crash and feedback issues.
const DefaultIssueRepo = "yiyiSmallti/precinct-alcove"

const (
	maxCrashLogPreview = 32 << 10 // 32 KiB tail of crash.log
	maxAppLogExcerpt   = 8 << 10  // 8 KiB tail of alcove.log
	maxIssueURLBody    = 5500     // keep GitHub new-issue URL well under browser/server limits
)

// CrashReport is a redacted report built from logs/crash.log after an unexpected exit.
type CrashReport struct {
	ID              string    `json:"id"`
	DetectedAt      time.Time `json:"detectedAt"`
	AppVersion      string    `json:"appVersion"`
	OS              string    `json:"os"`
	Arch            string    `json:"arch"`
	GoVersion       string    `json:"goVersion"`
	Summary         string    `json:"summary"`
	RedactedCrash   string    `json:"redactedCrash"`
	RedactedAppLog  string    `json:"redactedAppLog,omitempty"`
	Redactions      int       `json:"redactions"`
	KeychainSkipped bool      `json:"keychainSkipped,omitempty"`
	FileSize        int64     `json:"fileSize"`
	FileModUnixNano int64     `json:"fileModUnixNano"`
}

// CrashState records which crash log snapshot has already been shown/acknowledged.
type CrashState struct {
	LastID          string `json:"lastId,omitempty"`
	LastSize        int64  `json:"lastSize,omitempty"`
	LastModUnixNano int64  `json:"lastModUnixNano,omitempty"`
	AcknowledgedAt  string `json:"acknowledgedAt,omitempty"`
}

func (a *App) crashLogPath() string   { return filepath.Join(a.Layout.Logs(), "crash.log") }
func (a *App) appLogPath() string     { return filepath.Join(a.Layout.Logs(), "alcove.log") }
func (a *App) crashStatePath() string { return filepath.Join(a.Layout.Logs(), "crash-state.json") }

// DetectPendingCrash checks whether logs/crash.log contains a new crash since
// the last acknowledged snapshot. Returns (nil, nil) when there is no new crash.
func (a *App) DetectPendingCrash() (*CrashReport, error) {
	rep, err := a.LatestCrashReport()
	if err != nil || rep == nil {
		return nil, err
	}
	var st CrashState
	if err := fsutil.ReadJSON(a.crashStatePath(), &st); err != nil {
		return rep, nil
	}
	if st.LastID == rep.ID || (st.LastSize == rep.FileSize && st.LastModUnixNano == rep.FileModUnixNano) {
		return nil, nil
	}
	return rep, nil
}

// LatestCrashReport reads and redacts logs/crash.log (if non-empty) regardless
// of whether it was already acknowledged. Returns (nil, nil) when no crash log exists.
func (a *App) LatestCrashReport() (*CrashReport, error) {
	p := a.crashLogPath()
	fi, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if fi.Size() == 0 {
		return nil, nil
	}
	rawCrash, err := readFileTail(p, maxCrashLogPreview)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(rawCrash)) == "" {
		return nil, nil
	}

	secrets, keychainErr := a.secretValues()
	home, _ := os.UserHomeDir()
	redactedCrash, n1 := diag.RedactString(string(rawCrash), secrets, home)

	var redactedAppLog string
	var n2 int
	if rawApp, err := readFileTail(a.appLogPath(), maxAppLogExcerpt); err == nil && len(rawApp) > 0 {
		redactedAppLog, n2 = diag.RedactString(string(rawApp), secrets, home)
	}

	h := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", fi.Size(), fi.ModTime().UnixNano(), redactedCrash)))
	ver := a.cfg.AlcoveVersion
	if ver == "" {
		ver = "dev"
	}
	return &CrashReport{
		ID:              hex.EncodeToString(h[:8]),
		DetectedAt:      fi.ModTime().UTC(),
		AppVersion:      ver,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		GoVersion:       runtime.Version(),
		Summary:         extractCrashSummary(redactedCrash),
		RedactedCrash:   strings.TrimSpace(redactedCrash),
		RedactedAppLog:  strings.TrimSpace(redactedAppLog),
		Redactions:      n1 + n2,
		KeychainSkipped: keychainErr != nil,
		FileSize:        fi.Size(),
		FileModUnixNano: fi.ModTime().UnixNano(),
	}, nil
}

// AcknowledgeCrashReport marks report as seen so it does not prompt again on the next launch.
func (a *App) AcknowledgeCrashReport(report CrashReport) error {
	if err := os.MkdirAll(a.Layout.Logs(), 0o700); err != nil {
		return err
	}
	st := CrashState{
		LastID:          report.ID,
		LastSize:        report.FileSize,
		LastModUnixNano: report.FileModUnixNano,
		AcknowledgedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	return fsutil.WriteJSON(a.crashStatePath(), st, 0o600)
}

// FormatCrashReportMarkdown formats a crash report for copying or pasting into a GitHub issue.
func FormatCrashReportMarkdown(report CrashReport, userNotes string, includeLogs bool) string {
	var b strings.Builder
	b.WriteString("## 崩溃摘要\n\n")
	if s := strings.TrimSpace(report.Summary); s != "" {
		b.WriteString(s + "\n\n")
	}
	b.WriteString("## 运行环境\n\n")
	fmt.Fprintf(&b, "- Alcove 版本：`%s`\n", orNA(report.AppVersion))
	fmt.Fprintf(&b, "- 系统：`%s/%s`\n", orNA(report.OS), orNA(report.Arch))
	fmt.Fprintf(&b, "- Go 版本：`%s`\n", orNA(report.GoVersion))
	if !report.DetectedAt.IsZero() {
		fmt.Fprintf(&b, "- 崩溃时间：`%s`\n", report.DetectedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "- 日志脱敏：已自动脱敏 %d 处敏感信息\n", report.Redactions)

	if notes := strings.TrimSpace(userNotes); notes != "" {
		b.WriteString("\n## 复现步骤 / 补充说明\n\n")
		b.WriteString(notes + "\n")
	}

	if includeLogs {
		if c := strings.TrimSpace(report.RedactedCrash); c != "" {
			b.WriteString("\n## 崩溃日志（已脱敏）\n\n```text\n")
			b.WriteString(c)
			b.WriteString("\n```\n")
		}
		if l := strings.TrimSpace(report.RedactedAppLog); l != "" {
			b.WriteString("\n## 近期运行日志（已脱敏）\n\n```text\n")
			b.WriteString(l)
			b.WriteString("\n```\n")
		}
	}
	return b.String()
}

// BuildCrashIssueURL builds a prefilled GitHub new-issue URL for a crash report.
// If the full markdown exceeds safe URL query bounds, the body is truncated with
// a note telling the user they can paste the full copied report.
func BuildCrashIssueURL(repo string, report CrashReport, userNotes string, includeLogs bool) (string, bool) {
	if strings.TrimSpace(repo) == "" {
		repo = DefaultIssueRepo
	}
	title := "[崩溃报告] " + truncateRunes(firstNonEmpty(report.Summary, "应用意外退出"), 80)
	body := FormatCrashReportMarkdown(report, userNotes, includeLogs)
	truncated := false
	if len(body) > maxIssueURLBody {
		truncated = true
		body = truncateUTF8Bytes(body, maxIssueURLBody-120) +
			"\n```\n\n> 注：完整脱敏日志超出链接长度限制，已在应用内提供「复制报告」按钮，可直接粘贴到此处。\n"
	}
	q := url.Values{}
	q.Set("title", title)
	q.Set("labels", "bug,crash")
	q.Set("body", body)
	return "https://github.com/" + strings.Trim(repo, "/") + "/issues/new?" + q.Encode(), truncated
}

func extractCrashSummary(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "panic:") ||
			strings.HasPrefix(lower, "fatal error:") ||
			strings.HasPrefix(lower, "runtime error:") ||
			strings.HasPrefix(lower, "sig") {
			return truncateRunes(line, 140)
		}
	}
	for _, raw := range strings.Split(text, "\n") {
		if line := strings.TrimSpace(raw); line != "" {
			return truncateRunes(line, 140)
		}
	}
	return "应用意外退出"
}

func readFileTail(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() <= limit {
		return io.ReadAll(f)
	}
	if _, err := f.Seek(-limit, io.SeekEnd); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if i := strings.IndexByte(string(b), '\n'); i >= 0 && i+1 < len(b) {
		b = b[i+1:]
	}
	return b, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func orNA(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return s
}
