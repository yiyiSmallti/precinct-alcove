//go:build e2e && !windows

package app

// Rewinding and forking a task of an executor other than Index, against a
// real executor process (e2e/fakeruntime): one that forks its agent's
// session (session/fork) and one that cannot, whose new session is told
// the conversation with its first message.
//
// Failure modes: the fork not asked of the executor, or asked with the
// wrong turns; a rebuilt session getting no history, or getting it twice;
// the window's transcript and the executor's session cut at different
// places.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestAgentChatExecutors(t *testing.T) {
	work, err := os.MkdirTemp("", "chat-agent-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	bin := filepath.Join(work, "fakeruntime")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakeruntime: %v\n%s", err, out)
	}
	logFile := filepath.Join(work, "runtime.log")
	a, err := New(Config{DataDir: filepath.Join(work, "data"), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range []alrt.ProviderSpec{
		{Kind: "forks", Title: "能分叉", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_LOG=" + logFile, "FAKE_RUNTIME_FORK=1"}},
		{Kind: "plain", Title: "不能分叉", Plugin: "@precinct/e2e", Command: bin, Env: []string{"FAKE_RUNTIME_LOG=" + logFile}},
	} {
		if err := a.Runtimes.RegisterProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(work, "ws")
	os.MkdirAll(dir, 0o755)
	w, err := a.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := events.Snapshot{Entries: []events.Entry{
		{Kind: events.User, Text: "第一步"},
		{Kind: events.Assistant, Text: "做完第一步"},
		{Kind: events.User, Text: "第二步"},
		{Kind: events.Assistant, Text: "做完第二步"},
	}}
	logged := func() string { b, _ := os.ReadFile(logFile); return string(b) }

	// The executor forks: no history is carried, the agent session is its.
	src := tasks.Task{ID: "chat-forks", Title: "分步", Runtime: "forks"}
	if err := a.Tasks.Put(w.ID, src); err != nil {
		t.Fatal(err)
	}
	p, err := a.PlanChat(w.ID, src, snap, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PublishChat(p, ChatNext(src, false, "chat-forked", "分叉 · "), nil); err != nil {
		t.Fatal(err)
	}
	if p.Next.Rebuilt || p.Next.AgentSession != "agent-chat-forked" || a.Tasks.Seed(w.ID, "chat-forked") != "" {
		t.Fatalf("native fork: %+v", p.Next)
	}
	if !strings.Contains(logged(), "fork chat-forks chat-forked 1 1") {
		t.Fatalf("fork not asked:\n%s", logged())
	}

	// It cannot: the rewound task's first prompt carries the history.
	src = tasks.Task{ID: "chat-plain", Title: "分步", Runtime: "plain"}
	if err := a.Tasks.Put(w.ID, src); err != nil {
		t.Fatal(err)
	}
	if p, err = a.PlanChat(w.ID, src, snap, 2); err != nil {
		t.Fatal(err)
	}
	if err := a.PublishChat(p, ChatNext(src, true, "chat-rebuilt", ""), nil); err != nil {
		t.Fatal(err)
	}
	if !p.Next.Rebuilt {
		t.Fatalf("not rebuilt: %+v", p.Next)
	}
	saved, _ := a.Tasks.Get(w.ID, "chat-rebuilt")
	proc, err := a.OpenTaskRuntime(context.Background(), w.ID, &saved)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, text := range []string{"换个做法", "继续"} {
		if _, err := a.promptTask(ctx, proc, w.ID, "chat-rebuilt", text); err != nil {
			t.Fatal(err)
		}
	}
	var first, second string
	for _, l := range strings.Split(logged(), "\n") {
		if strings.HasPrefix(l, "prompt chat-rebuilt ") {
			if first == "" {
				first = l
			} else {
				second = l
			}
		}
	}
	if !strings.Contains(first, "做完第一步") || strings.Contains(first, "第二步") || !strings.HasSuffix(first, "换个做法") {
		t.Fatalf("first prompt: %q", first)
	}
	if !strings.HasSuffix(second, " 继续") || strings.Contains(second, "做完第一步") {
		t.Fatalf("second prompt: %q", second)
	}
}
