package app

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// lockedSecrets is a credential store nobody can read.
type lockedSecrets struct{ credentials.SecretStore }

func (lockedSecrets) Get(string) ([]byte, error) { return nil, errors.New("locked") }

func guidanceApp(t *testing.T) *App {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func appendLog(t *testing.T, a *App, name, text string) {
	t.Helper()
	p := a.logFile(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

const (
	firstCrash  = "panic: first one\n\ngoroutine 1 [running]:\nmain.a()\n\t/src/main.go:1 +0x1\n"
	secondCrash = "runtime: out of memory: cannot allocate\nfatal error: out of memory\n\ngoroutine 7 [running]:\nmain.b()\n\t/src/main.go:2 +0x1\n"
)

func startup(t *testing.T, a *App, version string, now time.Time) *CrashReport {
	t.Helper()
	rep, err := a.StartupCrash(version, now)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestStartupCrashAsksOnce(t *testing.T) {
	a := guidanceApp(t)
	now := time.Now()
	if rep := startup(t, a, "1.0.0", now); rep != nil {
		t.Fatalf("a crash without a crash log: %+v", rep)
	}
	appendLog(t, a, "crash.log", firstCrash+secondCrash)
	rep := startup(t, a, "1.1.0", now)
	if rep == nil || rep.Version != "1.0.0" || !strings.HasPrefix(rep.Crash, "runtime: out of memory") || strings.Contains(rep.Crash, "first one") {
		t.Fatalf("report %+v", rep)
	}
	if rep := startup(t, a, "1.1.0", now); rep != nil {
		t.Fatalf("asked twice: %+v", rep)
	}
	if rep, err := a.LatestCrash(); err != nil || rep == nil {
		t.Fatalf("cannot be opened again: %v %v", rep, err)
	}
	// Cleared by the cleanup, then a crash shorter than what was there.
	if err := os.Truncate(a.logFile("crash.log"), 0); err != nil {
		t.Fatal(err)
	}
	if rep := startup(t, a, "1.1.0", now); rep != nil {
		t.Fatalf("a cleared log: %+v", rep)
	}
	appendLog(t, a, "crash.log", firstCrash)
	if rep := startup(t, a, "1.1.0", now); rep == nil || rep.Summary != "panic: first one" {
		t.Fatalf("after clearing: %+v", rep)
	}
}

// The cleanup empties the log while Alcove runs, and this very run crashes
// with more to say than the log held: all of it is new.
func TestCrashAfterCleanupIsWhole(t *testing.T) {
	for _, next := range []string{firstCrash + secondCrash, secondCrash} {
		a := guidanceApp(t)
		appendLog(t, a, "crash.log", secondCrash)
		startup(t, a, "1.0.0", time.Now())
		e := a.UninstallEnv()
		logs := e.Plan(t.Context()).Items
		logs = slices.DeleteFunc(logs, func(it UninstallItem) bool { return it.ID != "cache:logs" })
		if len(logs) != 1 {
			t.Fatalf("items %+v", logs)
		}
		if it := e.Remove(t.Context(), logs[0]); it.State != UninstallRemoved {
			t.Fatalf("%+v", it)
		}
		appendLog(t, a, "crash.log", next)
		rep := startup(t, a, "1.0.0", time.Now())
		if rep == nil || rep.Version != "1.0.0" || !strings.HasPrefix(rep.Crash, "runtime: out of memory") {
			t.Fatalf("report %+v", rep)
		}
	}
}

// The first start of a version that keeps the record does not dig up a crash
// from long ago.
func TestStartupCrashLeavesOldOnesAlone(t *testing.T) {
	a := guidanceApp(t)
	appendLog(t, a, "crash.log", firstCrash)
	if rep := startup(t, a, "1.0.0", time.Now().Add(48*time.Hour)); rep != nil {
		t.Fatalf("an old crash: %+v", rep)
	}
	b := guidanceApp(t)
	appendLog(t, b, "crash.log", firstCrash)
	if rep := startup(t, b, "1.0.0", time.Now()); rep == nil || rep.Version != "" {
		t.Fatalf("a fresh crash: %+v", rep)
	}
}

func TestCrashReportIsRedacted(t *testing.T) {
	a := guidanceApp(t)
	if _, err := a.Creds.Add("k", "deepseek-official", "", "hunter2-secret-value", ""); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	appendLog(t, a, "crash.log", "panic: open "+filepath.Join(home, "合同.txt")+" with hunter2-secret-value\n\ngoroutine 1 [running]:\n")
	appendLog(t, a, "alcove.log", "task \"写辞职信\" used hunter2-secret-value\n")
	rep, err := a.LatestCrash()
	if err != nil || rep == nil {
		t.Fatal(rep, err)
	}
	all := rep.Issue("", true, true)
	for _, leak := range []string{"hunter2", "合同", "辞职信", home} {
		if strings.Contains(all.Text(), leak) {
			t.Errorf("%q leaked:\n%s", leak, all.Text())
		}
	}
	if rep.Redactions == 0 {
		t.Error("nothing counted")
	}
	// Left out means left out, the title too.
	bare := rep.Issue("我在切换任务", false, false).Text()
	if strings.Contains(bare, "panic") || strings.Contains(bare, "task") || !strings.Contains(bare, "我在切换任务") {
		t.Errorf("without logs:\n%s", bare)
	}
}

func TestNoLogWithoutCredentialStore(t *testing.T) {
	a := guidanceApp(t)
	if _, err := a.Creds.Add("k", "deepseek-official", "", "hunter2-secret-value", ""); err != nil {
		t.Fatal(err)
	}
	appendLog(t, a, "crash.log", firstCrash)
	appendLog(t, a, "alcove.log", "line\n")
	a.Creds.Secrets = lockedSecrets{a.Creds.Secrets}
	rep, err := a.LatestCrash()
	if err != nil || rep == nil || !rep.Unredacted || rep.Crash != "" || rep.AppLog != "" || strings.Contains(rep.Summary, "first") {
		t.Fatalf("report %+v %v", rep, err)
	}
	if text, _, err := a.FeedbackLog(); err == nil || text != "" {
		t.Fatalf("feedback log %q %v", text, err)
	}
}

func TestIssueURLFits(t *testing.T) {
	body := "开头\n\n" + fenced(strings.Repeat("日志里的一行 & 一些字\n", 2000))
	is := Issue{Title: "[崩溃] 标题", Labels: "bug", Body: body}
	for _, limit := range []int{issueURLMax("windows"), issueURLMax("darwin")} {
		link, cut := is.url(limit)
		if !cut || len(link) > limit || len(link) < limit-300 {
			t.Fatalf("limit %d: %d cut=%v", limit, len(link), cut)
		}
		u, err := url.Parse(link)
		if err != nil || u.Host != "github.com" || u.Path != "/"+DefaultIssueRepo+"/issues/new" {
			t.Fatal(link, err)
		}
		got := u.Query().Get("body")
		if !strings.HasPrefix(got, "开头") || !strings.Contains(got, "剪贴板") || strings.Count(got, "```")%2 != 0 || strings.ContainsRune(got, '�') {
			t.Fatalf("body %q", got)
		}
	}
	short := Issue{Title: "t", Labels: "bug", Body: "短 & 完整\n"}
	link, cut := short.URL()
	if u, err := url.Parse(link); cut || err != nil || u.Query().Get("body") != short.Body || u.Query().Get("title") != "t" {
		t.Fatal(link, cut, err)
	}
	if f := fenced("a\n```\nb"); strings.Count(f, "```") != 2 {
		t.Fatalf("the text closes its own block: %q", f)
	}
}

func TestFeedbackIssue(t *testing.T) {
	env := FeedbackEnv{Version: "1.2.3", OS: "darwin", Arch: "arm64", Runtime: "index", Channel: "stable"}
	full := Feedback{Category: FeedbackFeature, Description: "想要深色图标\n细节", Env: &env, Log: "一行日志"}.Issue()
	if full.Title != "[建议] 想要深色图标" || full.Labels != "enhancement" ||
		!strings.Contains(full.Body, "1.2.3") || !strings.Contains(full.Body, "一行日志") {
		t.Fatalf("%+v", full)
	}
	if is := (Feedback{Category: FeedbackBug, Title: "坏了", Description: "说明"}).Issue(); is.Body != "说明\n" || is.Title != "[问题] 坏了" {
		t.Fatalf("%+v", is)
	}
}

// The window of a resident host logs in the host's folder.
func TestHostWindowUsesSharedLogs(t *testing.T) {
	data := t.TempDir()
	a, err := New(Config{DataDir: filepath.Join(data, "host", "window"), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if !a.HostWindow() || a.logFile("x") != filepath.Join(data, "logs", "x") || a.UninstallEnv().DataDir != data {
		t.Fatalf("%v %s", a.HostWindow(), a.logFile("x"))
	}
	if guidanceApp(t).HostWindow() {
		t.Fatal("an ordinary Alcove taken for a host's window")
	}
}
