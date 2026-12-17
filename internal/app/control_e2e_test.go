//go:build e2e && !windows

package app

// 任务包 21: the alcove command against a running Alcove, over its socket:
// a real shell takes what `terminal open --text` types and `terminal read`
// shows its screen; an Index worker gets its brief on a runtime, and when
// its turn ends without a report the coordinator hears of it.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
)

func TestControlEndToEnd(t *testing.T) {
	work, err := os.MkdirTemp("", "cli-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(work) })
	t.Setenv("SHELL", "/bin/sh")
	bin, log := filepath.Join(work, "fakeruntime"), filepath.Join(work, "runtime.log")
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakeruntime: %v\n%s", err, out)
	}
	t.Setenv("FAKE_RUNTIME_LOG", log)
	t.Setenv("FAKE_RUNTIME_BUSY_MS", "1500")
	t.Setenv("FAKE_RUNTIME_STATUS", "1")
	data, index := filepath.Join(work, "data"), filepath.Join(work, "index.js")
	if err := os.WriteFile(index, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{DataDir: data, Secrets: &memSecrets{m: map[string][]byte{}}, Node: bin, IndexBin: index, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	terms := NewHostTerminals(a)
	a.Terminals = terms
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer terms.HangUp()
	if _, err := a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", ""); err != nil {
		t.Fatal(err)
	}
	other, err := a.Creds.Add("另一个", "deepseek-official", "http://127.0.0.1:9", "sk-e2e-2", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "ws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Workspaces.Create("项目", dir); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) map[string]any {
		t.Helper()
		var out, problems strings.Builder
		code := cli.Main(ctx, &cli.Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &problems, Getenv: func(string) string { return "" }, Cwd: dir, Data: data}, append(args, "--json"))
		var got struct {
			OK     bool
			Result map[string]any
		}
		if err := json.Unmarshal([]byte(out.String()), &got); err != nil || code != 0 || !got.OK {
			t.Fatalf("alcove %v: exit %d %s %s", args, code, out.String(), problems.String())
		}
		return got.Result
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(40 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never: " + what)
			}
		}
	}

	id := run("terminal", "open", "--text", "echo alcove-$((40+2)); echo cli=$ALCOVE_CLI_COMMAND")["task"].(map[string]any)["id"].(string)
	eventually("the shell answers", func() bool {
		text := run("terminal", "read", "--terminal", id)["text"].(string)
		return strings.Contains(text, "alcove-42") && strings.Contains(text, "cli="+filepath.Join(data, "control"))
	})
	run("terminal", "close", "--terminal", id)
	if got := run("terminal", "wait", "--terminal", id, "--for", "exit", "--timeout-ms", "10000"); got["state"] != "exited" {
		t.Fatal(got)
	}
	if text := run("terminal", "read", "--terminal", id)["text"].(string); !strings.Contains(text, "alcove-42") {
		t.Fatalf("the saved screen: %q", text)
	}

	d := run("orchestration", "worker-start", "--spec", "看看 README", "--agent", "index")["dispatch"].(map[string]any)
	sid := d["session"].(string)
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "prompt "+sid) {
		t.Fatalf("the runtime got no brief: %v\n%s", d, b)
	}
	mail := run("orchestration", "check", "--wait", "--timeout-ms", "40000")["text"].(string)
	if !strings.Contains(mail, "还没汇报结果") {
		t.Fatal(mail)
	}
	run("orchestration", "send", "--from", "dispatch:"+d["id"].(string), "--type", "worker_done", "--outcome", "succeeded", "--subject", "看完了")
	if got := run("orchestration", "task-list")["tasks"].([]any)[0].(map[string]any); got["status"] != "completed" {
		t.Fatal(got)
	}

	// Another Index worker, on a model it names: a process of its own, and
	// the next message to it goes to the same one.
	d = run("orchestration", "worker-start", "--spec", "换个模型看", "--agent", "index", "--model", "另一个/deepseek-v4-pro", "--effort", "high")["dispatch"].(map[string]any)
	sid = d["session"].(string)
	on := func() (models []string) {
		for _, info := range a.Runtimes.List() {
			if p := a.Runtimes.Get(info.Key); p != nil && info.Key.Pick != "" {
				if p.Spec.Credential != other.ID || p.Spec.ReasoningEffort != "high" {
					t.Fatalf("%+v", p.Spec)
				}
				models = append(models, p.Spec.Model)
			}
		}
		return models
	}
	if got := on(); len(got) != 1 || got[0] != "deepseek-v4-pro" {
		t.Fatalf("the picked model runs on %v", got)
	}
	run("task", "wait", "--task", sid)
	run("task", "send", "--task", sid, "--text", "接着看")
	if got := on(); len(got) != 1 {
		t.Fatalf("after the next message: %v", got)
	}
	if b, _ := os.ReadFile(log); strings.Count(string(b), "prompt "+sid) != 2 {
		t.Fatalf("%s", b)
	}
}
