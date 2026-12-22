//go:build e2e

// A dispatched task whose turn a restart of Alcove cut off, retried from the
// conversation, as reported on 2026-12-21: the retry opened a new session
// and the worker began again.
//
// Alcove, the daily plugin and Index are real; the model is scripted.
//
// Ways this can fail, each a row of the report:
//  1. The person is not told that the turn was cut off.
//  2. The retry opens another session, or asks for the folder again.
//  3. The session goes on without what it had done before the restart.
//  4. Its result does not end the ticket.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/retry-after-restart.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestRetryAfterRestart(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "任务做到一半 Alcove 重启：重试接着原来的会话做", file: "retry-after-restart.md"}
	defer func() {
		r.write(fmt.Sprintf("Alcove、daily 插件和 Index 是真的，模型是脚本。%s/%s · %s · %s", runtime.GOOS, runtime.GOARCH, filepath.Base(src), time.Now().UTC().Format(time.RFC3339)))
	}()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()

	const step = "sleep 90"
	var mu sync.Mutex
	var ticket, resumed string // the ticket to retry; the first worker request after the restart
	var restarted, working atomic.Bool
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		mu.Lock()
		defer mu.Unlock()
		var req struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		json.Unmarshal(body, &req)
		var trigger, text string
		worker, results := false, 0
		for _, msg := range req.Messages {
			for _, b := range messageBlocks(msg.Content) {
				switch b.Type {
				case "text":
					if msg.Role != "user" {
						continue
					}
					worker = worker || strings.Contains(b.Text, "执行一个任务。下面是任务材料")
					if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
						trigger, text, results = card.TriggerID, card.Text, 0
					}
				case "tool_result":
					results++
				}
			}
		}
		if worker {
			if !restarted.Load() {
				working.Store(true)
				return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": step, "description": "做一半"}}, ""
			}
			if resumed == "" {
				resumed = string(body)
			}
			return nil, "接着做完了。"
		}
		if trigger == "" {
			return nil, "好"
		}
		decide := func(d map[string]any) fakemodel.ToolCall {
			d["trigger_id"] = trigger
			return fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{d}}}
		}
		var plan []fakemodel.ToolCall
		switch {
		case strings.HasPrefix(text, "盘点"):
			plan = []fakemodel.ToolCall{decide(map[string]any{"kind": "accept", "title": "盘点文件夹", "worktree_name": "inventory", "acknowledgement": "好。"})}
		case strings.HasPrefix(text, "继续"):
			plan = []fakemodel.ToolCall{{Name: "orchestrator_ticket_retry", Input: map[string]any{"ticket_id": ticket}}, decide(map[string]any{"kind": "ignore", "reason": "已处理"})}
		}
		if results < len(plan) {
			return &plan[results], ""
		}
		return nil, "好"
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	view := &inboxView{items: map[string]map[string]any{}}
	var wsID string
	var asks atomic.Int32
	cfg := testConfig(t, work, app.Config{DataDir: filepath.Join(work, "data"), MeshListenAddr: "-", TrustedKeys: []ed25519.PublicKey{pub},
		Secrets: &memSecrets{m: map[string][]byte{}}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		Answerer: &scriptedAnswerer{outcome: alrt.AllowedOnce}, Inbox: view.post,
		ConfirmTask: func(context.Context, string, sidecar.TaskRequest) (string, bool) { asks.Add(1); return wsID, true }})
	start := func() *app.App {
		a, err := app.New(cfg)
		must(err)
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
		must(a.Start(ctx))
		return a
	}
	a := start()
	defer func() { a.Close() }()
	_, err = a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-retry", "")
	must(err)
	dir := filepath.Join(work, "资料")
	must(os.MkdirAll(dir, 0o755))
	ws, err := a.Workspaces.Create("资料", dir)
	must(err)
	wsID = ws.ID
	must(installSigned(ctx, a, priv, src, work))
	up := func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }
	must(waitFor(up, 60*time.Second))

	row := func() (p app.PanelTask) {
		for _, p := range a.PanelTasks() {
			if p.Plugin == dailyPlugin && p.Title == "盘点文件夹" {
				return p
			}
		}
		return p
	}
	sessions := func() (ids []string) {
		list, err := a.Tasks.List(wsID)
		must(err)
		for _, s := range list {
			ids = append(ids, s.ID)
		}
		slices.Sort(ids)
		return ids
	}
	told := func(s string) func() bool {
		return func() bool { return strings.Contains(strings.Join(view.texts(), "\n"), s) }
	}
	defer func() {
		if t.Failed() {
			raw, _ := os.ReadFile(filepath.Join(a.Layout.Logs(), "plugins.log"))
			t.Logf("plugins.log:\n%s\n对话：%s\n面板：%+v", raw, strings.Join(view.texts(), " | "), row())
		}
	}()

	must(a.Sidecars.InboxInput(ctx, dailyPlugin, "in-1", "盘点一下资料文件夹", time.Now()))
	must(waitFor(func() bool { return working.Load() && row().ID != "" && told("已在工作区")() }, 90*time.Second))
	mu.Lock()
	ticket = row().ID
	mu.Unlock()
	before := sessions()

	a.Close()
	restarted.Store(true)
	a = start()
	must(waitFor(up, 60*time.Second))
	err = waitFor(func() bool { return row().State == "waiting" }, 60*time.Second)
	r.step("重启后任务标成中断，等人处理", err, "面板 "+row().State)

	must(a.Sidecars.InboxInput(ctx, dailyPlugin, "in-2", "继续", time.Now()))
	err = waitFor(told("已在原来的会话里接着做"), 60*time.Second)
	r.step("说「继续」，对话里告知在原来的会话里接着做", err, "")
	var body string
	err = waitFor(func() bool { mu.Lock(); defer mu.Unlock(); body = resumed; return body != "" }, 60*time.Second)
	if err == nil && !strings.Contains(body, step) {
		err = errors.New("the session lost what it did before the restart")
	}
	r.step("执行者看得到重启前自己做过的步骤", err, "")
	err = nil
	if after := sessions(); len(before) != 1 || !slices.Equal(before, after) || asks.Load() != 1 {
		err = fmt.Errorf("sessions %v, then %v; asked for a folder %d times", before, after, asks.Load())
	}
	r.step("没有新开会话，也没再问文件夹", err, fmt.Sprintf("%v", before))
	err = waitFor(func() bool { s := row().State; return s != "waiting" && s != "queued" && s != "running" }, 60*time.Second)
	r.step("做完的结果记到这个任务上", err, "面板 "+row().State)
}
