package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	maxCrashScan  = 2 << 20  // how far back the last crash is looked for
	maxCrashShown = 24 << 10 // the start of a crash says the most
	maxLogShown   = 8 << 10  // the tail of alcove.log
	// A crash with no record of an earlier start beside it (the first start
	// of a version that keeps one) is offered only while it is fresh.
	freshCrash = 24 * time.Hour
)

// CrashReport is one crash out of logs/crash.log, redacted for a public
// issue.
type CrashReport struct {
	At         time.Time
	Version    string // the version that crashed, "" when not known
	OS, Arch   string
	GoVersion  string
	Summary    string
	Crash      string
	AppLog     string // the tail of alcove.log
	Redactions int
	// Unredacted: the credential store could not be read, so no log text is
	// in the report.
	Unredacted bool
	LogPath    string // the log itself, to look at on this computer
}

// crashState is logs/crash-state.json: how much of crash.log was offered
// already, and the version that started last.
type crashState struct {
	Offset  int64  `json:"offset"`
	Version string `json:"version"`
}

func (a *App) logFile(name string) string { return filepath.Join(a.sharedRoot(), "logs", name) }

// StartupCrash is called once a start, with the running version: it returns
// the crash that ended an earlier run, nil when there is none, and records
// that it was offered, so that it asks once. It can be opened again with
// LatestCrash.
func (a *App) StartupCrash(version string, now time.Time) (*CrashReport, error) {
	statePath := a.logFile("crash-state.json")
	var st crashState
	_, statErr := os.Stat(statePath)
	known := statErr == nil && fsutil.ReadJSON(statePath, &st) == nil
	fi, err := os.Stat(a.logFile("crash.log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var size int64
	if fi != nil {
		size = fi.Size()
	}
	from := st.Offset
	if from > size {
		from = 0 // the log was cleared
	}
	var rep *CrashReport
	if size > from && (known || now.Sub(fi.ModTime()) < freshCrash) {
		if rep, err = a.crashFrom(from); err != nil {
			return nil, err
		}
		if rep != nil {
			rep.Version = st.Version
		}
	}
	return rep, fsutil.WriteJSON(statePath, crashState{Offset: size, Version: version}, 0o600)
}

// forgetCrashOffset is for a crash.log just emptied: what is written to it
// next is new from its first byte, however long it gets.
func forgetCrashOffset(statePath string) error {
	var st crashState
	if fsutil.ReadJSON(statePath, &st) != nil || st.Offset == 0 {
		return nil // StartupCrash starts over from a record it cannot read
	}
	st.Offset = 0
	return fsutil.WriteJSON(statePath, st, 0o600)
}

// LatestCrash is the last crash in crash.log, offered before or not; nil
// when there is none.
func (a *App) LatestCrash() (*CrashReport, error) { return a.crashFrom(0) }

// crashStart is the line a Go crash starts with.
var crashStart = regexp.MustCompile(`(?m)^(?:panic: |fatal error: |SIG[A-Z]+: |runtime: |unexpected fault address )`)

func (a *App) crashFrom(from int64) (*CrashReport, error) {
	path := a.logFile("crash.log")
	raw, mod, err := readFrom(path, from, maxCrashScan)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(lastCrash(string(raw)))
	if text == "" {
		return nil, nil
	}
	if len(text) > maxCrashShown {
		text = strings.ToValidUTF8(text[:maxCrashShown], "") + "\n…"
	}
	rep := &CrashReport{At: mod, OS: runtime.GOOS, Arch: runtime.GOARCH, GoVersion: runtime.Version(), LogPath: path}
	crash, n, err := a.publicText(text)
	if err != nil {
		rep.Unredacted = true
		rep.Summary = "应用意外退出"
		return rep, nil
	}
	rep.Crash, rep.Redactions = crash, n
	rep.Summary = truncateRunes(strings.SplitN(crash, "\n", 2)[0], 120)
	if log, _, err := a.recentLog(); err == nil {
		rep.AppLog = log
	}
	return rep, nil
}

// lastCrash cuts out the last crash of a log that only grows. The lines
// "runtime: …" can come before the "fatal error:" of the same crash, with no
// goroutine between them.
func lastCrash(s string) string {
	at := crashStart.FindAllStringIndex(s, -1)
	if len(at) == 0 {
		return s
	}
	i := len(at) - 1
	for i > 0 && !strings.Contains(s[at[i-1][0]:at[i][0]], "\ngoroutine ") {
		i--
	}
	return s[at[i][0]:]
}

// recentLog is the tail of alcove.log, redacted for a public issue.
func (a *App) recentLog() (string, int, error) {
	path := a.logFile("alcove.log")
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	raw, _, err := readFrom(path, max(0, fi.Size()-maxLogShown), maxLogShown)
	if err != nil {
		return "", 0, err
	}
	s := string(raw)
	if fi.Size() > maxLogShown {
		// Start at a line.
		_, s, _ = strings.Cut(s, "\n")
	}
	s, n, err := a.publicText(s)
	return strings.TrimSpace(s), n, err
}

// readFrom reads path from an offset to its end, its last limit bytes when
// that is more, and when it was last written.
func readFrom(path string, from, limit int64) ([]byte, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	if from = max(from, fi.Size()-limit); from < 0 {
		from = 0
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, time.Time{}, err
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	return b, fi.ModTime(), err
}

// Issue writes the report as a GitHub issue, with the user's notes and the
// logs they chose to add.
func (r CrashReport) Issue(notes string, crash, appLog bool) Issue {
	var b strings.Builder
	if notes = strings.TrimSpace(notes); notes != "" {
		fmt.Fprintf(&b, "## 当时在做什么\n\n%s\n\n", notes)
	}
	summary := r.Summary
	if !crash {
		// What the crash said goes with its log.
		summary = "应用意外退出"
	}
	b.WriteString("## 运行环境\n\n")
	if r.Version != "" {
		fmt.Fprintf(&b, "- Alcove 版本：%s\n", r.Version)
	}
	fmt.Fprintf(&b, "- 系统：%s/%s\n- Go 版本：%s\n", r.OS, r.Arch, r.GoVersion)
	if !r.At.IsZero() {
		fmt.Fprintf(&b, "- 崩溃时间：%s\n", r.At.UTC().Format("2006-01-02 15:04 UTC"))
	}
	if crash && r.Crash != "" {
		b.WriteString("\n## 崩溃日志（已脱敏）\n\n" + fenced(r.Crash))
	}
	if appLog && r.AppLog != "" {
		b.WriteString("\n## 运行日志（已脱敏）\n\n" + fenced(r.AppLog))
	}
	return Issue{Title: "[崩溃] " + truncateRunes(summary, 80), Labels: "bug", Body: b.String()}
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
