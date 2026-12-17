//go:build darwin && e2e

// A dispatched task as the user lives it, replayed from a real one of
// 2026-12-15: Index hands work to the default executor (Pi), which cannot
// start (exit 127); it is handed out again, and the request for a folder
// waits 15 hours unseen while Index says the task is running.
//
// The window, the app, the daily plugin and Index are real. The model is
// scripted, and "Pi" is a program that exits 127, as Pi did.
//
// Ways this can fail, each a row of the report:
//  1. While the folder is not chosen yet, the panel says the task runs, or
//     Index reads a ticket that is being worked on.
//  2. Nothing tells a user who is not looking at the window; or it pops up
//     at one who is; or its click does not lead to the request.
//  3. Words added while the folder is not chosen are lost, or reported as a
//     delivery that failed.
//  4. The chosen executor does not start and the conversation says nothing,
//     leaves out which executor and why, or the panel goes on saying it
//     runs.
//  5. Handing the task out again asks for the folder a second time.
//  6. It cannot be handed to another executor; or another one is taken
//     without being asked for; or one that does not exist is accepted.
//  7. Once it runs, the task stays marked as waiting for the user.
//  8. A request the user declined lends a folder to the next try.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/dispatch-truth.md and, with ALCOVE_SCREENS, the window's
// pictures.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const workerMark = "你在替用户的助手（Index）执行一个任务"

// dispatchModel scripts Index: it accepts the request, reads the tickets
// when asked how it goes, and hands the ticket out again when told to. A
// worker writes one file and reports.
type dispatchModel struct {
	mu      sync.Mutex
	ticket  string   // the ticket the next retry or note is about
	read    string   // what the tickets resource last said
	retries []string // what each retry answered
	worker  string   // the last request of a worker
}

func (m *dispatchModel) get(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
}

func (m *dispatchModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	json.Unmarshal(body, &req)
	var trigger, text string
	var results []string
	worker := false
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if strings.Contains(b.Text, workerMark) {
					worker, results = true, nil
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, results = card.TriggerID, card.Text, nil
				}
			case "tool_result":
				results = append(results, string(b.Content))
			}
		}
	}
	if worker {
		m.worker = string(body)
		if len(results) == 0 {
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "ls > inventory.txt", "description": "列出文件"}}, ""
		}
		return nil, "盘点完了，清单写在 inventory.txt。"
	}
	if trigger == "" {
		return nil, "好"
	}
	route := func(d map[string]any) fakemodel.ToolCall {
		d["trigger_id"] = trigger
		return fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{d}}}
	}
	done := route(map[string]any{"kind": "ignore", "reason": "已处理"})
	retry := func(executor string) fakemodel.ToolCall {
		in := map[string]any{"ticket_id": m.ticket}
		if executor != "" {
			in["executor"] = executor
		}
		return fakemodel.ToolCall{Name: "orchestrator_ticket_retry", Input: in}
	}
	var plan []fakemodel.ToolCall
	switch {
	case strings.HasPrefix(text, "盘点"):
		plan = []fakemodel.ToolCall{route(map[string]any{"kind": "accept", "title": "盘点文件夹", "worktree_name": "inventory", "acknowledgement": "好，我安排人盘点。"})}
	case strings.HasPrefix(text, "到哪了"):
		plan = []fakemodel.ToolCall{{Name: "orchestrator_read", Input: map[string]any{"resource": "tickets"}}, done}
		if len(results) > 0 {
			m.read = results[0]
		}
	case strings.HasPrefix(text, "补充"):
		plan = []fakemodel.ToolCall{route(map[string]any{"kind": "attach", "ticket_id": m.ticket})}
	case strings.HasPrefix(text, "再试一次"):
		plan = []fakemodel.ToolCall{retry(""), done}
	case strings.HasPrefix(text, "换人"):
		plan = []fakemodel.ToolCall{retry("nobody"), retry("index"), done}
	}
	if len(results) > 0 && strings.Contains(text, "试") || strings.HasPrefix(text, "换人") {
		m.retries = results
	}
	if len(results) < len(plan) {
		c := plan[len(results)]
		return &c, ""
	}
	return nil, "好"
}

func TestDispatchTruth(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "派出去的任务说实话：等你选文件夹、执行者起不来、重派", file: "dispatch-truth.md"}
	defer func() {
		r.write(fmt.Sprintf("真实窗口、daily 插件和 Index，模型是脚本，「Pi」是一个一启动就以 127 退出的程序。%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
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
	bot := &dispatchModel{}
	model.Respond = bot.respond

	type note struct{ plugin, title, subtitle, body string }
	var notes []note
	var notesMu sync.Mutex
	var front atomic.Bool
	var asks atomic.Int32
	sh := shell.New(nil)
	sh.Notify = func(plugin, title, subtitle, body string) {
		notesMu.Lock()
		notes = append(notes, note{plugin, title, subtitle, body})
		notesMu.Unlock()
	}
	sh.Active = front.Load
	asking := func() (out []note) {
		notesMu.Lock()
		defer notesMu.Unlock()
		for _, n := range notes {
			if strings.Contains(n.subtitle+n.body, "文件夹") && strings.Contains(n.subtitle+n.body, "盘点文件夹") {
				out = append(out, n)
			}
		}
		return out
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	view := &inboxView{items: map[string]map[string]any{}}
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.ScratchDir = filepath.Join(work, "scratch")
	cfg.SidecarUI = sh
	cfg.Inbox = func(plugin string, raw json.RawMessage) error {
		view.post(plugin, raw)
		return sh.Inbox(plugin, raw)
	}
	cfg.ConfirmTask = func(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool) {
		asks.Add(1)
		return sh.ConfirmTask(ctx, plugin, req)
	}
	a := testApp(t, work, cfg)
	defer a.Close()
	sh.App = a
	must(a.Start(ctx))
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s\ninbox: %s\nretries: %q\nnotes: %+v", strings.Join(rec.logs, "\n"), strings.Join(view.texts(), " | "), bot.retries, notes)
			rec.mu.Unlock()
		}
	}()

	broken := filepath.Join(work, "pi")
	must(os.WriteFile(broken, []byte("#!/bin/sh\necho 'env: node: No such file or directory' >&2\nexit 127\n"), 0o755))
	must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "pi", Title: "Pi", Plugin: "@precinct/e2e", Command: broken, Mode: "managed", ReadOnly: true}))
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-dispatch", "")
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential, st.DefaultRuntime = cred.ID, "pi"
	must(a.SaveSettings(st))
	dir := filepath.Join(work, "资料")
	must(os.MkdirAll(dir, 0o755))
	must(os.WriteFile(filepath.Join(dir, "a.md"), []byte("a\n"), 0o644))
	ws, err := a.Workspaces.Create("资料", dir)
	must(err)
	must(installSigned(ctx, a, priv, src, work))
	must(waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second))
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	n := 0
	shot := func(name string) {
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			n++
			if f, err := os.Create(filepath.Join(d, fmt.Sprintf("%02d-%s.png", n, name))); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	say := func(id, text string) {
		t.Helper()
		must(a.Sidecars.InboxInput(ctx, dailyPlugin, id, text, time.Now()))
	}
	row := func() app.PanelTask {
		for _, p := range a.PanelTasks() {
			if p.Plugin == dailyPlugin && p.Title == "盘点文件夹" {
				return p
			}
		}
		return app.PanelTask{}
	}
	// settled waits for cond, and says what the panel showed if it never held.
	settled := func(d time.Duration, cond func() bool) error {
		if err := waitFor(func() bool { tt.Frame(); return cond() }, d); err != nil {
			return fmt.Errorf("%w；面板 %q；对话 %s", err, row().State, strings.Join(view.texts(), " | "))
		}
		return nil
	}
	cardUp := func() bool { return tt.HasText("在「资料」里运行") }

	// The user is elsewhere when the request for a folder comes.
	say("in-1", "盘点一下资料文件夹")
	must(settled(60*time.Second, func() bool { return asks.Load() == 1 && row().ID != "" }))
	bot.get(func() { bot.ticket = row().ID })
	err = settled(5*time.Second, func() bool { return len(asking()) == 1 })
	r.step("窗口不在前面时，系统通知说有任务在等你选文件夹", err, fmt.Sprintf("%+v", asking()))
	if got := asking(); len(got) > 0 {
		sh.OpenInbox(got[0].plugin)
	} else {
		sh.OpenInbox(dailyPlugin)
	}
	err = settled(5*time.Second, cardUp)
	r.step("点通知就到那张确认卡", err, "")
	if err != nil {
		return
	}
	shot("waiting-for-folder")
	err = settled(5*time.Second, func() bool { return row().State == "waiting" })
	r.step("没选文件夹之前，任务面板是「待处理」，不是「进行中」", err, "面板 "+row().State)
	say("in-2", "到哪了")
	err = settled(60*time.Second, func() bool { var s string; bot.get(func() { s = bot.read }); return s != "" })
	var read string
	bot.get(func() { read = bot.read })
	if err == nil && !strings.Contains(read, "person/workspace") {
		err = fmt.Errorf("the tickets Index reads: %s", read)
	}
	r.step("问 Index 到哪了，她读到的是「等主人选文件夹」", err, "")
	say("in-3", "补充：只数 md 文件")
	time.Sleep(3 * time.Second)
	bot.get(func() { bot.read = "" })
	say("in-4", "到哪了")
	must(settled(60*time.Second, func() bool { var s string; bot.get(func() { s = bot.read }); return s != "" }))
	bot.get(func() { read = bot.read })
	err = nil
	if strings.Contains(read, "person/delivery") {
		err = fmt.Errorf("the note counts as a failed delivery: %s", read)
	}
	r.step("等的时候补一句，不会变成「没送到」", err, "")

	// The folder is chosen; Pi exits 127.
	must(tt.Click("在「资料」里运行"))
	told := func(min int) func() bool {
		return func() bool {
			n := 0
			for _, s := range view.texts() {
				if strings.Contains(s, "没能开始") && strings.Contains(s, "Pi") && strings.Contains(s, "node: No such file") &&
					strings.Contains(s, "127") && !strings.Contains(s, "jsonrpc") {
					n++
				}
			}
			return n >= min
		}
	}
	err = settled(60*time.Second, told(1))
	r.step("执行者起不来，对话里直接说没开始、是谁、为什么", err, "")
	shot("executor-failed")
	err = settled(5*time.Second, func() bool { return row().State == "waiting" })
	r.step("没开始的任务，面板不再说「进行中」", err, "面板 "+row().State)

	// Handed out again as it was: the same folder, the same executor.
	say("in-5", "再试一次")
	err = settled(60*time.Second, func() bool { return told(2)() || asks.Load() > 1 })
	if err == nil && asks.Load() > 1 {
		err = fmt.Errorf("asked for the folder %d times", asks.Load())
	}
	r.step("重派沿用选过的文件夹，不再问；执行者没被悄悄换掉", err, fmt.Sprintf("共问 %d 次", asks.Load()))
	if cardUp() {
		must(tt.Click("在「资料」里运行"))
		settled(30*time.Second, told(2))
	}

	// Handed to another executor, which works.
	before := asks.Load()
	say("in-6", "换人：让 Index 自己做")
	file := filepath.Join(dir, "inventory.txt")
	made := func() bool {
		matches, _ := filepath.Glob(filepath.Join(a.Layout.Worktrees(), ws.ID, "*", "inventory.txt"))
		_, err := os.Stat(file)
		return err == nil || len(matches) > 0
	}
	err = settled(90*time.Second, made)
	if err == nil && asks.Load() != before {
		err = fmt.Errorf("asked for the folder again")
	}
	r.step("换成 Index 后在同一个文件夹里跑完，没再问", err, "写出 inventory.txt")
	var retries []string
	bot.get(func() { retries = append(retries, bot.retries...) })
	err = nil
	if len(retries) == 0 || !strings.Contains(strings.ToLower(retries[0]), "unknown executor") {
		err = fmt.Errorf("answers %q", retries)
	}
	r.step("指定一个不存在的执行者会被拒绝", err, "")
	err = settled(30*time.Second, func() bool { s := row().State; return s != "waiting" && s != "queued" })
	r.step("跑起来以后不再标「待处理」", err, "面板 "+row().State)
	err = settled(60*time.Second, func() bool {
		var s string
		bot.get(func() { s = bot.worker })
		return strings.Contains(s, "只数 md 文件")
	})
	r.step("等文件夹时补的那句话交到了执行者手里", err, "")
	shot("running-on-index")
}
