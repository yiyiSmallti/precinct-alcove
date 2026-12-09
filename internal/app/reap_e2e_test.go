//go:build e2e && !windows

package app

// ADR 0017 验收 6: Alcove dies while a runtime runs (here it simply never
// closes); the next Alcove on the data directory ends that runtime's process
// group before it launches anything, so no orphan stays, and the task opens
// on a fresh runtime. A pid the ledger names that now runs something else is
// left alone.
//
// Failure modes: the runtime left running after the restart; a process that
// merely reused the pid killed; the ledger kept growing.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestReapRuntimesAfterCrash(t *testing.T) {
	work := t.TempDir()
	bin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	pids := filepath.Join(work, "pids")
	data := filepath.Join(work, "data")
	secrets := &memSecrets{m: map[string][]byte{}}
	open := func() *App {
		a, err := New(Config{DataDir: data, Secrets: secrets})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", "")
		a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "fake", Title: "假", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_PID_FILE=" + pids}})
		return a
	}
	a := open()
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, _ := a.Workspaces.Create("项目", dir)
	task := tasks.Task{ID: "chat-1", Runtime: "fake"}
	if _, err := a.OpenTaskRuntime(context.Background(), w.ID, &task); err != nil {
		t.Fatal(err)
	}
	first := pidIn(t, pids)
	// A stranger whose pid the ledger names: not a runtime, left alone.
	sleeper := exec.Command("sleep", "60")
	sleeper.Start()
	defer sleeper.Process.Kill()
	// A runtime that exited after the crash, leaving a tool subprocess in
	// its group: the group is ended too.
	leaderStart := time.Now().Add(-time.Second).Format("Mon Jan _2 15:04:05 2006")
	leader := exec.Command("/bin/sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $!")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := leader.Output()
	if err != nil {
		t.Fatal(err)
	}
	orphan, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	ledger := filepath.Join(data, "host", "children.json")
	b, _ := os.ReadFile(ledger)
	os.WriteFile(ledger, []byte(strings.TrimSuffix(strings.TrimSpace(string(b)), "]")+
		`,{"pid":`+strconv.Itoa(sleeper.Process.Pid)+`,"command":"/x/fakeruntime","started":"Mon Jan  1 00:00:00 2001"}`+
		`,{"pid":`+strconv.Itoa(leader.Process.Pid)+`,"command":"/bin/sh","started":"`+leaderStart+`"}]`), 0o600)

	// "Crash": a is never closed. The next Alcove reaps on start.
	b2 := open()
	defer b2.Close()
	if alive(first) {
		t.Fatalf("runtime %d still runs after the restart", first)
	}
	if !alive(sleeper.Process.Pid) {
		t.Fatal("a process that reused a recorded pid was killed")
	}
	if alive(orphan) {
		t.Fatal("the tool subprocess of an exited runtime still runs")
	}
	os.Remove(pids)
	if _, err := b2.OpenTaskRuntime(context.Background(), w.ID, &task); err != nil {
		t.Fatal(err)
	}
	if second := pidIn(t, pids); second == first {
		t.Fatal("no fresh runtime")
	}
	if got, _ := os.ReadFile(ledger); strings.Count(string(got), `"pid"`) != 1 {
		t.Fatalf("ledger after restart: %s", got)
	}
}

func pidIn(t *testing.T, file string) int {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil {
			if f := strings.Fields(string(b)); len(f) > 0 {
				n, _ := strconv.Atoi(f[0])
				return n
			}
		}
	}
	t.Fatal("no runtime pid")
	return 0
}

func alive(pid int) bool {
	for i := 0; i < 20; i++ {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		// A killed child of this process stays a zombie until reaped.
		if out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output(); strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}
