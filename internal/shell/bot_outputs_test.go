package shell

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestFindBotOutputs(t *testing.T) {
	dir := t.TempDir()
	put := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"项目 V1.0-交付包.zip", "项目 V1.0/frontend/index.html", "项目 V1.0/materials/手册.pdf", "项目 V1.0/materials/源代码.pdf", "项目 V1.0/build/check.html", "项目 V1.0/tools/main.py", "notes.md", "报告 A.pdf", "A.pdf", "未交付.pdf", ".private/a.pdf", "Run.app/index.html"} {
		put(filepath.Join(dir, path))
	}
	outside := t.TempDir()
	put(filepath.Join(outside, "secret.pdf"))
	if err := os.Symlink(outside, filepath.Join(dir, "redirect")); err != nil {
		t.Log(err)
	}
	reply := "项目目录为「项目 V1.0/」（入口 frontend/index.html），压缩包为「项目 V1.0-交付包.zip」。materials/ 下手册.pdf 与源代码.pdf。 [报告](报告%20A.pdf)  redirect/secret.pdf .private/a.pdf Run.app/index.html ../escape.pdf 失效.zip https://example.org/未交付.pdf"
	files := findBotOutputs(dir, reply, []string{"notes.md", "notes.md", filepath.Join(outside, "secret.pdf"), "项目 V1.0/tools/main.py"})
	var got []string
	for _, f := range files {
		got = append(got, filepath.ToSlash(f.rel))
	}
	want := []string{"项目 V1.0", "项目 V1.0-交付包.zip", "报告 A.pdf", "项目 V1.0/materials/手册.pdf", "项目 V1.0/materials/源代码.pdf", "项目 V1.0/frontend/index.html", "notes.md", "项目 V1.0/frontend", "项目 V1.0/materials"}
	if !slices.Equal(got, want) {
		t.Fatalf("outputs %q, want %q", got, want)
	}
}

func TestBotOutputPanel(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"交付包.zip", "手册.pdf", "源代码.pdf", "index.html", "说明.md", "首页.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reply := "交付包.zip 手册.pdf 源代码.pdf index.html 首页.png"
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	v := taskPage(t, s, dir)
	r := &ev{sid: app.TaskSessionID(dailySource, "output")}
	openPage(s, v, r.sid)
	tk := v.tasks[r.sid]
	tk.meta.Source, tk.meta.Title = dailySource, "示例项目交付"
	r.user(s, "整理交付材料")
	r.tool(s, "doc", "write_file", `{"path":"说明.md","content":"file"}`, "ok", true)
	r.say(s, 1, 1, reply)
	opened, shown := make(chan string, 2), make(chan string, 2)
	s.OpenPath = func(p string) error { opened <- p; return nil }
	s.Reveal = func(p string) { shown <- p }
	home := s.App.Identity.ID
	for _, m := range []bots.Message{
		{ID: "question", From: "me", Kind: "message", Text: "帮我做一份软著申请材料", TS: time.Now().Add(-time.Minute)},
		{ID: "task-started-output", From: "bot", Kind: "message", Text: "已开始整理材料。", TS: time.Now()},
		{ID: "end", From: "bot", Kind: "message", Text: "交付包、用户手册和源代码已整理完成。", TS: time.Now().Add(time.Second)},
	} {
		if _, err := s.App.Chats.Upsert(home, "code", m); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.page = botPage(home, "code")
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		ch := s.bots.chats[botPage(home, "code")]
		return ch != nil && ch.outputs != nil && len(ch.outputs.files) > 0
	})
	tt.Advance(time.Second)
	tt.Frame()
	ch := s.botChatState(s.page)
	if !tt.HasText("任务产物") || !tt.HasText("最近记录") || !tt.HasText("源代码.pdf") {
		t.Fatal(tt.Texts())
	}
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	for _, test := range []struct {
		label string
		ch    chan string
	}{{"打开", opened}, {"在文件夹中显示", shown}} {
		click(test.label)
		select {
		case path := <-test.ch:
			if path != filepath.Join(dir, "交付包.zip") {
				t.Fatal(path)
			}
		case <-time.After(2 * time.Second):
			t.Fatal(test.label, tt.Texts())
		}
	}
	tt.SetSize(700, 620)
	tt.Frame()
	click("查看产物")
	if !tt.HasText("任务产物") {
		t.Fatal(tt.Texts())
	}
	click("搜索产物")
	tt.Type("PNG")
	tt.Frame()
	if !tt.HasText("首页.png") || tt.HasText("手册.pdf") {
		t.Fatal(tt.Texts())
	}
	tt.Type("不存在")
	tt.Frame()
	if !tt.HasText("未找到匹配项") {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("首页.png") {
		t.Fatal("query expanded secondary items")
	}
	click("其他 2 项")
	if !ch.outputs.expanded || !tt.HasText("首页.png") || !tt.HasText("说明.md") {
		t.Fatal(tt.Texts())
	}
	click("收起其他文件")
	if tt.HasText("首页.png") {
		t.Fatal("secondary files still shown")
	}
	if err := os.Remove(filepath.Join(dir, "交付包.zip")); err != nil {
		t.Fatal(err)
	}
	click("打开")
	until(t, tt, s, func() bool { return ch.outputs != nil && len(ch.outputs.files) == 5 })
	if len(opened) > 0 {
		t.Fatal("opened a missing file")
	}
}

func TestBotOutputsScopedToTask(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "first", "second")
	ct := app.Contact{Home: s.App.Identity.ID, ID: "code"}
	var w botWorkView
	for _, id := range []string{"first", "second"} {
		dir := filepath.Join(v.ws.Dir, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report.pdf"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		(&ev{sid: id}).say(s, 1, 1, id+"/report.pdf")
		w.jobs = append(w.jobs, botJob{v: v, task: v.tasks[id], state: markDone})
	}
	if got := s.outputSources(app.Contact{Home: "other", ID: ct.ID}, w); len(got) != 0 {
		t.Fatal("remote contact resolved local files")
	}
	ch := &botChat{}
	s.mu.Lock()
	s.loadBotOutputs(ch, s.outputSources(ct, w))
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(ch.outputs.files) == 2 })
	for _, f := range ch.outputs.files {
		if f.duplicate || filepath.Dir(f.rel) != ch.outputs.sources[f.source].task.meta.ID {
			t.Fatal(f.rel)
		}
	}
	w.jobs[1].state = markRun
	s.mu.Lock()
	s.loadBotOutputs(ch, s.outputSources(ct, w))
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(ch.outputs.files) == 1 })
	if ch.outputs.sources[ch.outputs.files[0].source].task != v.tasks["first"] {
		t.Fatal("stale output after rerun")
	}
}

func TestBotOutputDeliveryAndHistory(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{
		"新版本.zip", "新版本/申请材料/用户手册.pdf", "新版本/申请材料/源程序.pdf",
		"新版本/前端源码/index.html", "新版本/核验记录.md", "草稿/index.html", "草稿/说明.md", "旧版本.zip",
	} {
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := findBotOutputs(dir, "交付包「新版本.zip」，对应交付目录同名文件夹。入口前端源码/index.html，申请材料（用户手册.pdf、源程序.pdf），核验记录.md。", []string{"草稿/index.html", "草稿/说明.md"})
	older := findBotOutputs(dir, "旧版本.zip", nil)
	if len(older) != 1 {
		t.Fatal(older)
	}
	older[0].source = 1
	list := botOutputList{
		sources: []botOutputSource{{title: "交付报告"}, {title: "交付报告"}},
		files:   append(files, older...),
	}
	groups := list.groups("")
	if len(groups) != 2 || groups[0].previewCount() != 5 || groups[1].previewCount() != 1 {
		t.Fatal(groups)
	}
	var paths []string
	for _, f := range groups[0].files[:5] {
		paths = append(paths, filepath.ToSlash(f.rel))
	}
	want := []string{"新版本", "新版本.zip", "新版本/申请材料/源程序.pdf", "新版本/申请材料/用户手册.pdf", "新版本/前端源码/index.html"}
	if !slices.Equal(paths, want) {
		t.Fatal(paths)
	}
	if matches := list.groups("交付报告 PDF"); len(matches) != 1 || len(matches[0].files) != 2 {
		t.Fatal(matches)
	}
	if matches := list.groups("旧版本"); len(matches) != 1 || matches[0].source != 1 {
		t.Fatal(matches)
	}
	if matches := list.groups("草稿 说明"); len(matches) != 1 || len(matches[0].files) != 1 {
		t.Fatal(matches)
	}
}
