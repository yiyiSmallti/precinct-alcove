package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func startFakeBrain(t *testing.T, a *App, logPath string, extra ...string) {
	t.Helper()
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_FAKE_BRAIN="+logPath, "GORACE=atexit_sleep_ms=0")
	a.Sidecars.Env = append(a.Sidecars.Env, extra...)
	if err := a.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
}

func checkLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestCardCheckNoticeOnceAndAfterRestart(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	startFakeBrain(t, a, logPath)
	ctx := t.Context()
	c, err := a.Board.Put(board.Card{ID: "card-check-1", Title: "写报告", Body: "正文", DoneMeans: "有测试", UserWords: "原话",
		Assignee: "code", Home: a.Identity.ID, Origin: "index", State: board.Running, Delivered: true, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "做好了",
		Deliverable: json.RawMessage(`{"kind":"text","summary":"成果"}`)}); err != nil {
		t.Fatal(err)
	}
	got, _ := a.Board.Get(c.ID)
	if !got.AwaitingCheck() || got.CheckRound != 1 || got.CheckDelivered {
		t.Fatalf("pending state: %+v", got)
	}
	a.deliverLocal(ctx)
	got, _ = a.Board.Get(c.ID)
	if !got.CheckDelivered || got.CheckRound != 1 {
		t.Fatalf("notice not accepted: %+v", got)
	}
	log := checkLog(t, logPath)
	line := "check card-check-1 1 index "
	if strings.Count(log, line) != 1 {
		t.Fatalf("notice count %d in %q", strings.Count(log, line), log)
	}
	for _, want := range []string{`"写报告"`, `"正文"`, `"有测试"`, `"原话"`, `"做好了"`, `成果`} {
		if !strings.Contains(log, want) {
			t.Fatalf("notice misses %s: %s", want, log)
		}
	}
	a.deliverLocal(ctx)
	if n := strings.Count(checkLog(t, logPath), line); n != 1 {
		t.Fatalf("accepted notice resent (%d): %s", n, checkLog(t, logPath))
	}
	a.Close()

	log2 := filepath.Join(t.TempDir(), "brain2.log")
	a, err = New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startFakeBrain(t, a, log2)
	got, _ = a.Board.Get(c.ID)
	if !got.AwaitingCheck() || !got.CheckDelivered || got.CheckRound != 1 {
		t.Fatalf("notice state lost on restart: %+v", got)
	}
	a.deliverLocal(t.Context())
	if l := checkLog(t, log2); strings.Contains(l, "check card-check-1") {
		t.Fatalf("accepted notice resent after restart: %s", l)
	}
}

func TestCardCheckRetriesSameRoundWhenOfflineAndFailed(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()
	c, err := a.Board.Put(board.Card{ID: "card-check-2", Title: "离线补发", Assignee: "code", Home: a.Identity.ID,
		Origin: "index", State: board.Running, Delivered: true, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "好了"}); err != nil {
		t.Fatal(err)
	}
	// No brain yet: nothing is lost, the pump delivers it once one runs.
	a.deliverLocal(ctx)
	got, _ := a.Board.Get(c.ID)
	if got.CheckDelivered || got.CheckRound != 1 {
		t.Fatalf("offline changed state: %+v", got)
	}
	startFakeBrain(t, a, logPath, "ALCOVE_FAKE_BRAIN_CHECK=fail-first")
	a.deliverLocal(ctx)
	got, _ = a.Board.Get(c.ID)
	if got.CheckDelivered {
		t.Fatalf("failed send marked accepted: %+v", got)
	}
	if n := strings.Count(checkLog(t, logPath), "check card-check-2 1 "); n != 1 {
		t.Fatalf("first failed attempt %d: %s", n, checkLog(t, logPath))
	}
	a.deliverLocal(ctx)
	got, _ = a.Board.Get(c.ID)
	if !got.CheckDelivered || got.CheckRound != 1 {
		t.Fatalf("retry did not accept: %+v", got)
	}
	if n := strings.Count(checkLog(t, logPath), "check card-check-2 1 "); n != 2 {
		t.Fatalf("expected one resend of the same round, got %d: %s", n, checkLog(t, logPath))
	}
	a.deliverLocal(ctx)
	if n := strings.Count(checkLog(t, logPath), "check card-check-2 1 "); n != 2 {
		t.Fatalf("accepted notice resent after retry: %d", n)
	}
}

func TestCardCheckOldPluginMissingMethodIgnored(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startFakeBrain(t, a, logPath, "ALCOVE_FAKE_BRAIN_CHECK=missing")
	ctx := t.Context()
	c, err := a.Board.Put(board.Card{ID: "card-check-3", Title: "旧插件", Assignee: "code", Home: a.Identity.ID,
		Origin: "index", State: board.Running, Delivered: true, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "好了"}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		a.deliverLocal(ctx)
	}
	got, _ := a.Board.Get(c.ID)
	if !got.AwaitingCheck() || got.CheckDelivered || got.CheckRound != 1 {
		t.Fatalf("old plugin changed pending state: %+v", got)
	}
}

func TestCardCheckNewRoundAfterReturn(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "brain.log")
	a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startFakeBrain(t, a, logPath)
	ctx := t.Context()
	c, err := a.Board.Put(board.Card{ID: "card-check-4", Title: "退回重来", Assignee: "code", Home: a.Identity.ID,
		Origin: "index", State: board.Running, Delivered: true, Checker: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done, Note: "第一版"}); err != nil {
		t.Fatal(err)
	}
	a.deliverLocal(ctx)
	if _, err := a.CheckCard(ctx, c.ID, "index", "return", "再做一版"); err != nil {
		t.Fatal(err)
	}
	db, err := a.Scheduler()
	if err != nil {
		t.Fatal(err)
	}
	checkPendingCard(t, a, db, c.ID)
	got, _ := a.Board.Get(c.ID)
	if got.CheckRound != 2 || got.CheckDelivered || !got.AwaitingCheck() {
		t.Fatalf("new round not recorded: %+v", got)
	}
	a.deliverLocal(ctx)
	got, _ = a.Board.Get(c.ID)
	if !got.CheckDelivered || got.CheckRound != 2 {
		t.Fatalf("new round not sent: %+v", got)
	}
	if n := strings.Count(checkLog(t, logPath), "check card-check-4 2 "); n != 1 {
		t.Fatalf("second round count %d: %s", n, checkLog(t, logPath))
	}
}
