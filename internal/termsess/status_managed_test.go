package termsess

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The hooks go in at the first launch, once; they come back when they went
// missing; and after the user turns them off they stay out.
func TestManagedHooksRepairAndOff(t *testing.T) {
	statusHome(t)
	m := NewManagedHooks(t.TempDir())
	path := StatusPath("gemini")

	r := m.Ensure("gemini", "node", "/a/hook.cjs")
	if r.Problem != "" || !r.First || len(r.Wrote) != 1 || !strings.Contains(read(t, path), "status-BeforeTool") {
		t.Fatalf("%+v", r)
	}
	if r := m.Ensure("gemini", "node", "/a/hook.cjs"); r.First || len(r.Wrote) != 0 {
		t.Fatalf("装好了还在改：%+v", r)
	}
	if ok, why := m.Coverage("gemini"); !ok {
		t.Fatal(why)
	}

	// Deleted: put back, and not announced again.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if r := m.Ensure("gemini", "node", "/a/hook.cjs"); r.First || len(r.Wrote) != 1 || !strings.Contains(read(t, path), "status-BeforeTool") {
		t.Fatalf("没有补回：%+v", r)
	}
	// One handler taken out by hand: put back beside the user's.
	put(t, path, `{"hooks":{"BeforeTool":[{"hooks":[{"command":"mine"}]}]}}`)
	if r := m.Ensure("gemini", "node", "/a/hook.cjs"); len(r.Wrote) != 1 || !strings.Contains(read(t, path), "mine") || !strings.Contains(read(t, path), "status-AfterAgent") {
		t.Fatalf("%+v %s", r, read(t, path))
	}

	// This program off: taken out, the user's stays, and never put back.
	if err := m.SetProgram("gemini", false, "node", "/a/hook.cjs"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); strings.Contains(got, "hook.cjs") || !strings.Contains(got, "mine") {
		t.Fatal(got)
	}
	if r := m.Ensure("gemini", "node", "/a/hook.cjs"); len(r.Wrote) != 0 || strings.Contains(read(t, path), "hook.cjs") {
		t.Fatal("关掉后又装上了")
	}
	if ok, why := m.Coverage("gemini"); ok || why == "" {
		t.Fatal("关掉了还说状态准")
	}
	if err := m.SetProgram("gemini", true, "node", "/a/hook.cjs"); err != nil || !strings.Contains(read(t, path), "hook.cjs") {
		t.Fatal(err)
	}

	// All off: every program's hooks out, none put back, even where a
	// program ran.
	if err := os.MkdirAll(statusDir("qwen"), 0o700); err != nil {
		t.Fatal(err)
	}
	// At start only programs opened from Alcove before are mended.
	m.EnsureFound("node", "/a/hook.cjs")
	if _, err := os.Stat(StatusPath("qwen")); !os.IsNotExist(err) {
		t.Fatal("启动时给没在 Alcove 里打开过的 CLI 装了钩子")
	}
	m.Ensure("qwen", "node", "/a/hook.cjs")
	if err := os.Remove(StatusPath("qwen")); err != nil {
		t.Fatal(err)
	}
	m.EnsureFound("node", "/a/hook.cjs")
	if !strings.Contains(read(t, StatusPath("qwen")), "hook.cjs") {
		t.Fatal("启动时没有补回装过的 CLI 的钩子")
	}
	if err := m.SetAll(false, "node", "/a/hook.cjs"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, StatusPath("qwen")} {
		if strings.Contains(read(t, p), "hook.cjs") {
			t.Fatal(p, "没有卸掉")
		}
	}
	if out := m.EnsureFound("node", "/a/hook.cjs"); len(out) != 0 || m.Ensure("qwen", "node", "/a/hook.cjs").Wrote != nil {
		t.Fatal("全部关掉后又装上了", out)
	}
	if ok, _ := m.Coverage("qwen"); ok {
		t.Fatal("全部关掉了还说状态准")
	}
	if err := m.SetAll(true, "node", "/a/hook.cjs"); err != nil || !strings.Contains(read(t, StatusPath("qwen")), "hook.cjs") {
		t.Fatal(err)
	}
	// Programs that never ran here get nothing at startup.
	if _, err := os.Stat(StatusPath("devin")); !os.IsNotExist(err) {
		t.Fatal("给没装的 CLI 建了配置")
	}
}

// A file Alcove cannot merge safely is left byte for byte, and the reason
// is kept for the settings and the terminal to show; once it is fixed the
// hooks go in.
func TestManagedHooksLeaveOthers(t *testing.T) {
	statusHome(t)
	m := NewManagedHooks(t.TempDir())
	for program, text := range map[string]string{
		"devin":   "{\n// 注释\n}",                                      // not plain JSON
		"copilot": `{"version":1,"hooks":{"Stop":[{"bash":"mine"}]}}`, // someone else's under Alcove's name
		"amp":     "export default 1\n",
	} {
		path := StatusPath(program)
		put(t, path, text)
		r := m.Ensure(program, "node", "/a/hook.cjs")
		if r.Problem == "" || r.File == "" || len(r.Wrote) != 0 || read(t, path) != text {
			t.Errorf("%s: %+v %s", program, r, read(t, path))
		}
		if ok, why := m.Coverage(program); ok || why != r.Problem {
			t.Error(program, "没有说明为什么状态可能不准", why)
		}
		if p := m.Policy(program); p.Problem == "" || p.Installed {
			t.Errorf("%s: %+v", program, p)
		}
		// Turning them off leaves someone else's file alone too.
		if err := m.SetProgram(program, false, "node", "/a/hook.cjs"); read(t, path) != text || program != "devin" && err != nil {
			t.Error(program, err, read(t, path))
		}
		if err := m.SetProgram(program, true, "node", "/a/hook.cjs"); err == nil || read(t, path) != text {
			t.Error(program, "动了别人的文件")
		}
	}
	devin := StatusPath("devin")
	put(t, devin, `{"theme":"dark"}`)
	if r := m.Ensure("devin", "node", "/a/hook.cjs"); r.Problem != "" || !r.First || !strings.Contains(read(t, devin), `"theme": "dark"`) {
		t.Fatalf("%+v", r)
	}
	if p := m.Policy("devin"); p.Problem != "" {
		t.Fatal("修好后还留着旧问题", p.Problem)
	}
	backups, _ := filepath.Glob(devin + ".alcove-*.bak")
	if len(backups) == 0 {
		t.Fatal("没有备份")
	}
}

func TestHookCoverage(t *testing.T) {
	statusHome(t)
	m := NewManagedHooks(t.TempDir())
	for program, want := range map[string]bool{Claude: true, Codex: true, Shell: true, "opencode": false} {
		if ok, why := m.Coverage(program); ok != want || ok == (why != "") {
			t.Error(program, ok, why)
		}
	}
}
