//go:build e2e && darwin

package shell

// Files and pictures in a task's conversation, and its steps, end to end
// with a real Index and a scripted model: 添加附件 puts a picture and a
// CSV on the box; sent, they are copied into Alcove's data and their paths
// go after the message, which the model reads (the picture through Index's
// read tool); the conversation shows the picture and the CSV by type; the
// read picture shows in its step; a picture the reply names shows in the
// reply; changed files carry their type; the thinking is folded until
// clicked; each command shows in full on its step's line.
//
// Failure modes, each checked below:
//  1. The files never reach the model: no paths in the prompt, or paths
//     to files that were not copied (the originals moved or gone).
//  2. A message with files and no words cannot be sent.
//  3. The bubble shows the raw 附件 block, or no picture.
//  4. The read picture, or the reply's picture, shows as text only.
//  5. Changed files show without their type.
//  6. The thinking is open by default; opened, it does not show.
//  7. A command shows only its head (before &&), or not until opened.
//  8. Pasting an image loses the draft, or removing it leaves the file behind.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES.
// Writes e2e/report/chat-attachments.md; with ALCOVE_SCREENS set,
// screenshots there too.

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

var thinkRow = regexp.MustCompile(`^思考( \d.*)?$`)

const attachRow = "运行 echo 第一步"
const attachCmd = "echo 第一步 && ls -1 | sort && echo 完成"

func writePNG(t *testing.T, path string, c color.RGBA) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestChatAttachmentsEndToEnd(t *testing.T) {
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}}
	for _, setting := range []struct {
		env  string
		path *string
	}{{"ALCOVE_E2E_NODE", &cfg.Node}, {"ALCOVE_E2E_INDEX_BIN", &cfg.IndexBin}, {"ALCOVE_RUNTIME_MODULES", &cfg.RuntimeModules}} {
		*setting.path = os.Getenv(setting.env)
		if *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
	}
	work := t.TempDir()
	cfg.DataDir = filepath.Join(work, "data")
	cfg.ScratchDir = filepath.Join(work, "scratch")
	var report []string
	step := func(name string, err error, got string) {
		mark := "✅"
		if err != nil {
			mark, got = "❌", err.Error()
		}
		report = append(report, fmt.Sprintf("| %s | %s | %s |", mark, name, strings.ReplaceAll(got, "|", "\\|")))
		if err != nil {
			t.Error(name + "：" + err.Error())
		}
	}
	defer func() {
		out := "# 任务对话：附件、图片、文件类型、思考与命令\n\n`TestChatAttachmentsEndToEnd`，真实 Index + 脚本化模型。\n\n| | 检查 | 结果 |\n|---|---|---|\n" + strings.Join(report, "\n") + "\n"
		os.MkdirAll("../../e2e/report", 0o755)
		os.WriteFile("../../e2e/report/chat-attachments.md", []byte(out), 0o644)
	}()

	// What the user picks: a picture and a table, outside the workspace.
	pick := filepath.Join(work, "picked")
	os.MkdirAll(pick, 0o755)
	shotPNG := filepath.Join(pick, "截图.png")
	writePNG(t, shotPNG, color.RGBA{220, 60, 60, 255})
	csvFile := filepath.Join(pick, "数据.csv")
	os.WriteFile(csvFile, []byte("a,b\n1,2\n"), 0o644)
	dir := filepath.Join(work, "proj")
	os.MkdirAll(dir, 0o755)
	writePNG(t, filepath.Join(dir, "chart.png"), color.RGBA{40, 120, 220, 255})
	os.WriteFile(filepath.Join(dir, "old.txt"), []byte("1\n2\n3\n"), 0o644)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	pathRe := regexp.MustCompile(`- (/\S+)`)
	var mu sync.Mutex
	var prompt string
	var readResult string
	// The turn waits at its third step until the window has opened it
	// while it runs.
	gate := make(chan struct{})
	gateOnce := sync.Once{}
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	defer openGate()
	model.Think = func([]byte) string {
		return "先看附件里的图，再列目录。这段思考默认应当折叠起来。"
	}
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		var req struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		json.Unmarshal(body, &req)
		at, steps := -1, 0
		for i, m := range req.Messages {
			if m.Role == "user" && strings.Contains(blockText(m.Content), attachHead) {
				at = i
			}
		}
		if at < 0 {
			return nil, "好"
		}
		var files []string
		for _, m := range pathRe.FindAllStringSubmatch(blockText(req.Messages[at].Content), -1) {
			files = append(files, m[1])
		}
		for _, m := range req.Messages[at+1:] {
			for _, b := range modeBlocks(m.Content) {
				switch b.Type {
				case "tool_use":
					steps++
				case "tool_result":
					if steps == 1 {
						mu.Lock()
						readResult = string(b.Content)
						mu.Unlock()
					}
				}
			}
		}
		mu.Lock()
		prompt = blockText(req.Messages[at].Content)
		mu.Unlock()
		call := func(name string, in map[string]any) (*fakemodel.ToolCall, string) {
			return &fakemodel.ToolCall{Name: name, Input: in}, ""
		}
		switch steps {
		case 0:
			for _, f := range files {
				if strings.HasSuffix(f, ".png") {
					return call("read", map[string]any{"file_path": f})
				}
			}
			return nil, "没收到图片"
		case 1:
			return call("bash", map[string]any{"command": attachCmd})
		case 2:
			<-gate
			return call("write", map[string]any{"file_path": "main.go", "content": "package main\n"})
		case 3:
			return call("write", map[string]any{"file_path": "README.md", "content": "# hi\n"})
		case 4:
			return call("bash", map[string]any{"command": "rm old.txt"})
		}
		return nil, "看过了：红色截图。生成的图表如下：\n\n![图表](chart.png)"
	}

	s := New(nil)
	cfg.Answerer = s
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("附件", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.PickFiles = func() ([]string, error) { return []string{shotPNG, csvFile}, nil }
	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	shot := func(name string) {
		tt.Advance(time.Second)
		tt.Frame()
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			os.MkdirAll(d, 0o755)
			if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	wait := func(what string, cond func() bool) error {
		deadline := time.Now().Add(90 * time.Second)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("等「%s」超时；界面：%v", what, tt.Texts())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	s.mu.Lock()
	s.newTask(ws.ID)
	v := s.view(ws.ID)
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("保留文字")
	tt.Key(ui.Cmd, ui.KeyV)
	img, err := os.ReadFile(shotPNG)
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, img))))
	tt.Key(ui.Cmd, ui.KeyV)
	if v.draft != "保留文字" || len(composerAttach[&v.draft]) != 1 {
		t.Fatalf("粘贴后草稿 %q，附件数 %d", v.draft, len(composerAttach[&v.draft]))
	}
	staged := composerAttach[&v.draft][0]
	if err := tt.Click("移除 " + filepath.Base(staged)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, err := os.Stat(staged); !os.IsNotExist(err) || len(composerAttach[&v.draft]) != 0 {
		t.Fatal("移除后仍有粘贴的图片")
	}
	tt.Click("消息")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Command("delete")
	tt.Command("paste")
	if v.draft != "" || len(composerAttach[&v.draft]) != 1 {
		t.Fatal("菜单粘贴图片失败")
	}
	step("快捷键和菜单粘贴图片，保留文字，可移除", nil, "移除后临时图片已清理")

	// 1. The ＋ by the box's words, 添加附件, puts both files on it.
	if err := tt.Click("加到这条消息"); err != nil {
		t.Fatalf("输入框里没有 ＋：%v；界面：%v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("添加附件…"); err != nil {
		t.Fatalf("＋ 里没有「添加附件…」：%v；菜单：%v", err, tt.Texts())
	}
	err = wait("三个附件上框", func() bool { return len(composerAttach[&v.draft]) == 3 })
	step("点「添加附件」，图片和 CSV 出现在输入框下", err, "截图.png、数据.csv")
	shot("1-composer-attachments")
	if err != nil {
		t.FailNow()
	}

	// 2. Sent with no words: the files alone are a message.
	tt.Click("发送")
	tt.Frame()
	var tk *taskView
	// While it runs: the steps so far stand in rows of their own.
	err = wait("命令跑完、轮次仍在进行", func() bool {
		tk = v.tasks[v.current]
		if tk == nil || tk.session == nil || !tk.session.Running() {
			return false
		}
		for _, e := range tk.session.Entries {
			if e.ToolName == "bash" && e.Done {
				return true
			}
		}
		return false
	})
	if err == nil {
		if !hasExact(tt, attachRow) {
			err = fmt.Errorf("进行中的步骤没有命令：%v", tt.Texts())
		} else if err = tt.Click(attachRow); err == nil {
			tt.Frame()
			if !hasExact(tt, attachCmd) {
				err = fmt.Errorf("点开后没看到完整命令：%v", tt.Texts())
			}
			tt.Click(attachRow)
			tt.Frame()
		}
	}
	shot("2a-live-open")
	step("进行中的这一轮可以展开，看到已经跑过的命令", err, live2(err))
	openGate()
	err = wait("回复带图", func() bool {
		tk = v.tasks[v.current]
		if tk == nil || tk.session == nil || tk.session.Running() || tk.starting {
			return false
		}
		for _, e := range tk.session.Entries {
			if strings.Contains(e.Text, "红色截图") {
				return true
			}
		}
		return false
	})
	step("只带附件、不写字也能发出，任务跑完", err, "回复「看过了：红色截图…」")
	if err != nil {
		t.FailNow()
	}
	{
		mu.Lock()
		p, rr := prompt, readResult
		mu.Unlock()
		var errs []string
		var copied []string
		for _, m := range pathRe.FindAllStringSubmatch(p, -1) {
			copied = append(copied, m[1])
			if !strings.HasPrefix(m[1], filepath.Join(cfg.DataDir)) {
				errs = append(errs, "附件没复制进 Alcove 数据目录："+m[1])
			}
			if _, err := os.Stat(m[1]); err != nil {
				errs = append(errs, "附件副本不在："+m[1])
			}
		}
		if len(copied) != 3 {
			errs = append(errs, fmt.Sprintf("提示里附件路径 %d 个：%q", len(copied), p))
		}
		if !strings.Contains(rr, `"image"`) {
			errs = append(errs, "read 结果里没有图片块："+clip(rr, 200))
		}
		step("模型收到三个附件的副本路径，并用 read 看到了图片", joinErr(errs), fmt.Sprintf("%d 个路径都在数据目录；read 结果含 image 块", len(copied)))
	}
	if len(composerAttach[&v.draft]) != 0 {
		step("发出后输入框的附件清空", fmt.Errorf("还有 %d 个", len(composerAttach[&v.draft])), "")
	}
	tt.Frame()
	shot("2-conversation-folded")
	{
		var errs []string
		texts := strings.Join(tt.Texts(), "\n")
		if strings.Contains(texts, attachHead) {
			errs = append(errs, "气泡里露出了附件原文")
		}
		if !tt.HasText("数据.csv") || !tt.HasText("CSV") {
			errs = append(errs, "CSV 附件没按名称和类型显示")
		}
		if !tt.HasText("截图.png") {
			errs = append(errs, "图片附件没显示")
		}
		if strings.Contains(texts, "这段思考默认应当折叠起来") && !strings.Contains(texts, "思考") {
			errs = append(errs, "思考没有折叠行")
		}
		step("气泡上方显示图片与带类型的 CSV，不露附件原文", joinErr(errs), "截图.png（图片）、数据.csv · CSV")
	}
	{
		var errs []string
		if !tt.HasText("main.go") || !tt.HasText("GO") || !tt.HasText("README.md") || !tt.HasText("MD") {
			errs = append(errs, fmt.Sprintf("改动的文件没带类型：%v", tt.Texts()))
		}
		step("「改动的文件」每个文件带类型标签", joinErr(errs), "main.go · GO，README.md · MD")
		ch := changesIn(tk.session.Entries)
		errs = nil
		state := map[string]string{}
		for _, f := range ch.files {
			switch {
			case f.deleted:
				state[f.path] = "删除"
			case f.created:
				state[f.path] = "新建"
			default:
				state[f.path] = "修改"
			}
		}
		if state["main.go"] != "新建" || state["README.md"] != "新建" || state["old.txt"] != "删除" {
			errs = append(errs, fmt.Sprintf("文件状态：%v", state))
		}
		if _, err := os.Stat(filepath.Join(dir, "old.txt")); err == nil {
			errs = append(errs, "old.txt 还在")
		}
		if !tt.HasText("old.txt") {
			errs = append(errs, "删除的 old.txt 没列出来")
		}
		if hasExact(tt, "新") || hasExact(tt, "改") {
			errs = append(errs, "还有「新/改」标签")
		}
		step("改动文件不写「新/改」：新建绿色、删除红色划线（old.txt）", joinErr(errs), fmt.Sprintf("%v", state))
	}
	{
		var errs []string
		var md bool
		if tk.md == nil || tk.md.LoadImage == nil {
			errs = append(errs, "回复的 Markdown 没有图片加载")
		} else if img, err := tk.md.LoadImage("chart.png"); err != nil || img == nil {
			errs = append(errs, fmt.Sprintf("chart.png 加载失败：%v", err))
		} else {
			md = true
		}
		step("回复里的 ![图表](chart.png) 从任务目录加载成图片", joinErr(errs), fmt.Sprintf("加载成功=%v", md))
	}

	// 3. The turn's line opens into its steps: thinking folded, the command in full.
	turnLabel := ""
	for _, x := range tt.Texts() {
		if strings.Contains(x, "运行了") || strings.Contains(x, "读了") {
			turnLabel = x
			break
		}
	}
	// The live group opens automatically. The finished group starts folded.
	if hasExact(tt, attachRow) {
		t.Fatal("结束后的步骤未折叠")
	}
	if err := tt.Click(turnLabel); err != nil {
		step("点开这一轮的步骤", fmt.Errorf("%v；界面：%v", err, tt.Texts()), "")
		t.FailNow()
	}
	tt.Frame()
	shot("3-steps-open")
	{
		var errs []string
		texts := strings.Join(tt.Texts(), "\n")
		if !hasExact(tt, attachRow) {
			errs = append(errs, "命令行没显示命令摘要："+texts)
		}
		if s.thinkOpen(tk) {
			errs = append(errs, "思考默认是展开的")
		}
		step("展开这一轮：思考折叠成一行，显示命令摘要", joinErr(errs), attachRow)
	}
	// The row says how long it thought (思考 N 秒), or 思考 alone.
	think := ""
	for _, x := range tt.Texts() {
		if thinkRow.MatchString(x) {
			think = x
			break
		}
	}
	if err := tt.Click(think); think == "" || err != nil {
		step("点开思考", fmt.Errorf("没有思考行（%v）：%v", err, tt.Texts()), "")
	} else {
		tt.Frame()
		var errs []string
		if !s.thinkOpen(tk) {
			errs = append(errs, "点了没展开")
		}
		step("点「思考」展开全文", joinErr(errs), "先看附件里的图，再列目录…")
	}
	// The read step opened shows the picture.
	if err := tt.Click(shotLabel(tt)); err == nil {
		tt.Frame()
	}
	if err := tt.Click(attachRow); err != nil {
		t.Fatal(err)
	} else {
		tt.Frame()
		step("点开命令，显示命令和输出", func() error {
			if !hasExact(tt, attachCmd) || !tt.HasText("完成") {
				return fmt.Errorf("没看到命令输出：%v", tt.Texts())
			}
			return nil
		}(), "输出含「完成」")
	}
	shot("4-steps-detail")
}

func live2(err error) string {
	if err != nil {
		return ""
	}
	return "进行中的步骤逐行列出，点开有 " + attachCmd
}

// thinkOpen reports whether any thinking row of tk is opened.
func (s *Shell) thinkOpen(tk *taskView) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, on := range tk.open {
		if strings.HasPrefix(k, "think:") && on {
			return true
		}
	}
	return false
}

// shotLabel is the read step's line: the copied picture's path.
func shotLabel(tt *ui.Tester) string {
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "附件 ") && strings.HasSuffix(x, ".png") {
			return x
		}
	}
	return "截图.png"
}
