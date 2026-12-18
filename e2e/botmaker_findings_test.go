//go:build e2e

// 造 bot after alcove#116's remaining review findings. The host's bots.make
// is driven directly as 造 bot's brain would call it (no model: every case
// here is a script case, run in the sandbox), and the coding bot's delivery
// is a commit in the draft's workspace.
//
// Ways this can fail, each checked below:
//  1. A bot.json that lists the sandbox lifecycle tools (devices_candidates,
//     sandbox_open, sandbox_close) fails the folder check.
//  2. generate on a draft waiting on the add-contact page writes its files,
//     then fails (here: the coding workspace cannot be made); the draft is
//     still on the page and the old page's stamp installs the files that
//     were never checked or test-run.
//  3. After one delivery was taken back into the draft, a second script for
//     the coding bot cannot be handed over: the workspace and the draft
//     histories parted and the workspace refresh refuses.
//  4. 维护 (op=open) forgets which scripts the coding bot delivered, so an
//     unchanged delivered script over 200 lines fails the check.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (the device host), and a bot sandbox (macOS or Linux). Writes
// e2e/report/botmaker-findings.md.
package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

// shellScript is a script of n lines, over 造 bot's own limit when n > 200.
func shellScript(n int, tag string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	for i := 2; i < n; i++ {
		fmt.Fprintf(&b, ": %s step %d\n", tag, i)
	}
	b.WriteString("echo " + tag + "\n")
	return b.String()
}

func delegatedN(res map[string]any) int {
	d, _ := res["delegated"].([]any)
	return len(d)
}

func TestBotMakerFindings(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("script trials need the bot sandbox: macOS and Linux")
	}
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	cfg.MeshListenAddr = "-"
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.ScratchDir = filepath.Join(work, "scratch")
	if runtime.GOOS == "linux" {
		// Without its own init the Linux sandbox starts this test binary,
		// whose package setup cannot read the repository from inside.
		cfg.SandboxInit = filepath.Join(work, sandbox.InitBinary)
		build := exec.Command("go", "build", "-o", cfg.SandboxInit, "../cmd/alcove-sandbox-init")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", sandbox.InitBinary, err, out)
		}
	}
	r := &report{t: t, title: "造 bot：alcove#116 遗留意见（沙盒工具目录、确认页上的草稿再生成、编码工作区历史分叉、维护保留编码出处、技能来源变了）", file: "botmaker-findings.md"}
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotMakerFindings$' -count=1 -v`。宿主的 bots.make 直接按造 bot 大脑的调用方式驱动（不经模型，用例全是沙盒里的脚本用例）；编码 bot 的交付用草稿工作区里的一次提交模拟。",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), false)
	}()

	a := testApp(t, work, cfg)
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.Sandboxes == nil || a.Sandboxes.Kind() == "none" {
		r.step("这台设备支持沙盒", errors.New("Kind() = none"), "")
		return
	}
	home := a.Identity.ID

	make_ := func(p map[string]any) (map[string]any, error) {
		raw, _ := json.Marshal(p)
		res, err := a.Sidecars.Services.Bots.Make(ctx, "", "maker", raw)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		b, _ := json.Marshal(res)
		_ = json.Unmarshal(b, &out)
		return out, nil
	}
	confirmSpec := func() error {
		time.Sleep(10 * time.Millisecond) // after the spec, by the clock
		_, err := a.SendToBot(ctx, "", "maker", bots.ConfirmWords)
		return err
	}
	stage := func(id string) bots.DraftState { st, _ := a.Workshop.State(id); return st }
	waitStage := func(id, want string) error {
		err := waitFor(func() bool { return stage(id).Stage == want }, 90*time.Second)
		if err != nil {
			st := stage(id)
			return fmt.Errorf("stage %s, want %s; check %+v trial %+v", st.Stage, want, st.Check, st.Trial)
		}
		return nil
	}
	checkOf := func(res map[string]any) string { b, _ := json.Marshal(res["check"]); return string(b) }
	hello := map[string]string{
		"scripts/hello.sh":  "#!/bin/sh\necho HELLO-SANDBOX\n",
		"examples/hello.md": "---\ntrigger: script\nscript: scripts/hello.sh\nexpect: HELLO-SANDBOX\n---\n脚本用例：在沙盒里跑。\n",
	}
	def := func(id, name string, tools []string) map[string]any {
		return map[string]any{"id": id, "name": name, "signature": name + "：e2e",
			"tools": tools, "triggers": []any{map[string]any{"kind": "chat"}},
			"hands": map[string]any{"sandbox": true, "devices": "home", "workspaces": "none"}}
	}
	// newDraft writes a spec, has the owner confirm it and generates.
	newDraft := func(id, name, soul string, tools []string, files map[string]string) (map[string]any, error) {
		if _, err := make_(map[string]any{"op": "spec", "id": id, "spec": "## 目的\n" + name, "bot_json": def(id, name, tools), "soul": soul}); err != nil {
			return nil, fmt.Errorf("spec: %w", err)
		}
		if err := confirmSpec(); err != nil {
			return nil, err
		}
		return make_(map[string]any{"op": "generate", "id": id, "files": files})
	}

	// 1. The sandbox lifecycle tools are builtin.
	tools, _ := make_(map[string]any{"op": "tools"})
	toolsJSON, _ := json.Marshal(tools["builtin"])
	var err error
	for _, name := range []string{"devices_candidates", "sandbox_open", "sandbox_close"} {
		if !strings.Contains(string(toolsJSON), `"`+name+`"`) {
			err = errors.Join(err, fmt.Errorf("op=tools lacks %s", name))
		}
	}
	res, gerr := newDraft("sb-tool", "沙盒工具", "你是沙盒工具。先 devices_candidates 选设备，再 sandbox_open 开沙盒，用 sandbox_exec 跑 scripts/hello.sh，最后 sandbox_close。",
		[]string{"devices_candidates", "sandbox_open", "sandbox_exec", "sandbox_close"}, hello)
	err = errors.Join(err, gerr)
	if gerr == nil && !strings.Contains(checkOf(res), `"ok":true`) {
		err = errors.Join(err, fmt.Errorf("check %s", checkOf(res)))
	}
	if gerr == nil && err == nil {
		err = waitStage("sb-tool", bots.StageProposed)
	}
	r.step("工具白名单显式列出 devices_candidates、sandbox_open、sandbox_close：op=tools 列为内置工具，检查通过，脚本用例在沙盒里试跑全过、到确认页", err, checkOf(res))

	// 2. generate on a draft at the add-contact page, failing half-way.
	res, err = newDraft("stale-page", "旧确认页", "你是旧确认页。", []string{"memory_read"}, hello)
	if err == nil {
		err = waitStage("stale-page", bots.StageProposed)
	}
	var stamp string
	if err == nil {
		var page bots.Page
		page, err = a.BotDraftPage("stale-page")
		stamp = page.Stamp
	}
	r.step("草稿试跑全过、停在确认页", err, stamp)
	if err == nil {
		// The coding workspace of this draft cannot be made: a file is where
		// its folder goes.
		block := filepath.Join(cfg.ScratchDir, "造 bot", "stale-page")
		if err = os.MkdirAll(filepath.Dir(block), 0o755); err == nil {
			err = os.WriteFile(block, []byte("in the way\n"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, gerr := make_(map[string]any{"op": "generate", "id": "stale-page", "files": map[string]string{
			"scripts/hello.sh": "#!/bin/sh\necho CHANGED-NOT-TRIED\n", "scripts/big.sh": shellScript(250, "BIG")}})
		st := stage("stale-page")
		_, cerr := a.ConfirmBotDraft(ctx, "stale-page", stamp, nil)
		_, perr := a.BotDraftPage("stale-page")
		_, isContact := contactOf(a, home, "stale-page")
		switch {
		case gerr == nil || !strings.Contains(gerr.Error(), "准备工作区"):
			err = fmt.Errorf("generate: %v", gerr)
		case st.Stage == bots.StageProposed:
			err = fmt.Errorf("still on the add-contact page after the failed generate")
		case cerr == nil || isContact:
			err = errors.New("the old page's stamp installed files that were never test-run")
		case perr == nil:
			err = errors.New("the add-contact page is still offered")
		}
		r.step("确认页上的草稿再 generate、中途失败（准备编码工作区失败）：草稿先离开确认页，旧确认页的 stamp 确认不了，没试跑的文件装不进联系人", err,
			fmt.Sprintf("generate: %v；stage %s；旧 stamp 确认：%v", gerr, st.Stage, cerr))
	}

	// 3. Two deliveries of the coding bot for one draft.
	ws := ""
	res, err = newDraft("pdf-tool", "PDF 工具", "你是 PDF 工具。", []string{"memory_read"},
		map[string]string{"scripts/hello.sh": hello["scripts/hello.sh"], "examples/hello.md": hello["examples/hello.md"], "scripts/pdf.sh": shellScript(250, "PDF")})
	if err == nil {
		ws = stage("pdf-tool").Workspace
		if stage("pdf-tool").Stage != bots.StageCoding || ws == "" || delegatedN(res) != 1 {
			err = fmt.Errorf("stage %s workspace %q result %v", stage("pdf-tool").Stage, ws, res)
		}
	}
	r.step("超过 200 行的 scripts/pdf.sh 交给编码 bot：建卡、绑定草稿工作区、草稿等编码", err, ws)
	deliver := func(p, content, msg string) error {
		full := filepath.Join(ws, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o755); err != nil {
			return err
		}
		for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=编码", "-c", "user.email=code@alcove.local", "-c", "commit.gpgsign=false", "commit", "-qm", msg}} {
			if out, err := exec.Command("git", append([]string{"-C", ws}, args...)...).CombinedOutput(); err != nil {
				return fmt.Errorf("git %v: %v: %s", args, err, out)
			}
		}
		return nil
	}
	confirmPage := func(id string) (bots.Bot, error) {
		page, err := a.BotDraftPage(id)
		if err != nil {
			return bots.Bot{}, err
		}
		return a.ConfirmBotDraft(ctx, id, page.Stamp, nil)
	}
	if err == nil {
		err = deliver("scripts/pdf.sh", shellScript(250, "PDF-DELIVERED"), "编码 bot 交付 pdf.sh")
		if err == nil {
			res, err = make_(map[string]any{"op": "generate", "id": "pdf-tool"})
		}
		if err == nil {
			err = waitStage("pdf-tool", bots.StageProposed)
		}
		got, _ := os.ReadFile(filepath.Join(a.Workshop.Dir("pdf-tool"), "scripts", "pdf.sh"))
		if err == nil && !strings.Contains(string(got), "PDF-DELIVERED") {
			err = errors.New("the delivery was not taken back into the draft")
		}
		var installed bots.Bot
		if err == nil {
			installed, err = confirmPage("pdf-tool")
		}
		r.step("编码 bot 交付（工作区里一次提交）后 generate：取回草稿区、检查放行交付的长脚本、试跑全过；主人确认加为联系人", err, "check "+checkOf(res))
		if err == nil {
			// Checked on its own: the steps after it do not hang on it.
			coded, _ := os.ReadFile(filepath.Join(installed.Dir, ".coded.json"))
			r.step("装好的 bot 记下编码 bot 交付的脚本（.coded.json）", errIf(!strings.Contains(string(coded), "scripts/pdf.sh"), fmt.Sprintf(".coded.json %q", coded)), strings.Join(strings.Fields(string(coded)), ""))
		}
	}

	// 4. 维护 of a bot with a delivered script, changing only its SOUL.
	if err == nil {
		res, err = make_(map[string]any{"op": "open", "id": "pdf-tool"})
		st := stage("pdf-tool")
		var openErr error
		if err == nil && !slices.Contains(st.Coded, "scripts/pdf.sh") {
			openErr = fmt.Errorf("coded after open: %v", st.Coded)
		}
		if err == nil {
			_, err = make_(map[string]any{"op": "spec", "id": "pdf-tool", "spec": "## 目的\nPDF 工具\n\n## 第 2 版\n只改说话的口气。", "bot_json": def("pdf-tool", "PDF 工具", []string{"memory_read"}), "soul": "你是 PDF 工具，说话简短。"})
		}
		if err == nil {
			err = confirmSpec()
		}
		if err == nil {
			res, err = make_(map[string]any{"op": "generate", "id": "pdf-tool"})
		}
		if err == nil && !strings.Contains(checkOf(res), `"ok":true`) {
			err = fmt.Errorf("check %s", checkOf(res))
		}
		if err == nil {
			err = waitStage("pdf-tool", bots.StageProposed)
		}
		err = errors.Join(openErr, err)
		r.step("维护：open 带回编码出处，只改 SOUL 时交付的长脚本原样通过检查，试跑全过到确认页", err, fmt.Sprintf("open 后 coded %v；check %s", st.Coded, checkOf(res)))
		// Whatever the check said, the maintenance goes on to the next step.
		if s := stage("pdf-tool").Stage; s == bots.StageConfirmed || s == bots.StageProposed {
			err = nil
		}
	}

	// 1'. In that maintenance, a second script for the coding bot: the draft
	// took the first delivery back as a commit of its own, so the
	// workspace's and the draft's histories have parted.
	if err == nil {
		res, err = make_(map[string]any{"op": "generate", "id": "pdf-tool", "files": map[string]string{"scripts/ocr.sh": shellScript(230, "OCR")}})
		var draftHead []byte
		if err == nil {
			draftHead, err = exec.Command("git", "-C", a.Workshop.Dir("pdf-tool"), "rev-parse", "HEAD").Output()
		}
		if err == nil {
			if out, merr := exec.Command("git", "-C", ws, "merge-base", "--is-ancestor", strings.TrimSpace(string(draftHead)), "HEAD").CombinedOutput(); merr != nil {
				err = fmt.Errorf("the workspace lacks the draft's head %s: %v %s", strings.TrimSpace(string(draftHead)), merr, out)
			}
		}
		if err == nil && (stage("pdf-tool").Stage != bots.StageCoding || delegatedN(res) != 1) {
			err = fmt.Errorf("stage %s result %v", stage("pdf-tool").Stage, res)
		}
		log, _ := exec.Command("git", "-C", ws, "log", "--format=%s", "-8").Output()
		r.step("维护中同一草稿第二次交给编码 bot（两边历史已分叉）：工作区合入草稿区（草稿为准），建第二张卡", err, strings.ReplaceAll(strings.TrimSpace(string(log)), "\n", " ← "))
	}
	if err == nil {
		err = deliver("scripts/ocr.sh", shellScript(230, "OCR-DELIVERED"), "编码 bot 交付 ocr.sh")
		if err == nil {
			_, err = make_(map[string]any{"op": "generate", "id": "pdf-tool"})
		}
		if err == nil {
			err = waitStage("pdf-tool", bots.StageProposed)
		}
		var installed bots.Bot
		if err == nil {
			installed, err = confirmPage("pdf-tool")
		}
		coded, _ := os.ReadFile(filepath.Join(installed.Dir, ".coded.json"))
		if err == nil && (installed.Version != 2 || !strings.Contains(string(coded), "scripts/pdf.sh") || !strings.Contains(string(coded), "scripts/ocr.sh")) {
			err = fmt.Errorf("v%d .coded.json %q", installed.Version, coded)
		}
		r.step("第二次交付取回、试跑全过，确认后更新到第 2 版；.coded.json 记着两个交付的脚本", err, fmt.Sprintf("v%d；.coded.json %s", installed.Version, strings.Join(strings.Fields(string(coded)), "")))
	}

	// 5. The owner changes a skill the bot copied whole: 维护 says so, and
	// the check holds the regenerated skill to the source again.
	src := filepath.Join(work, "owner-skills", "weekly")
	put := func(rel, body string) {
		if werr := os.MkdirAll(filepath.Dir(filepath.Join(src, rel)), 0o755); werr != nil {
			t.Fatal(werr)
		}
		if werr := os.WriteFile(filepath.Join(src, rel), []byte(body), 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	put("SKILL.md", "---\nname: weekly\ndescription: 写周报\n---\n\n按 [模板](templates/week.md) 写。\n")
	put("templates/week.md", "## 本周\n")
	var installed bots.Bot
	_, err = make_(map[string]any{"op": "spec", "id": "weekly", "spec": "## 目的\n周报", "bot_json": def("weekly", "周报", []string{"memory_read"}), "soul": "你是周报。"})
	if err == nil {
		err = confirmSpec()
	}
	if err == nil {
		_, err = make_(map[string]any{"op": "generate", "id": "weekly", "files": hello, "skills_from": map[string]string{"weekly": src}})
	}
	if err == nil {
		err = waitStage("weekly", bots.StageProposed)
	}
	if err == nil {
		installed, err = confirmPage("weekly")
	}
	from, _ := os.ReadFile(filepath.Join(installed.Dir, ".skills-from.json"))
	if err == nil && !strings.Contains(string(from), src) {
		err = fmt.Errorf(".skills-from.json %q", from)
	}
	r.step("用 skills_from 整个复制了主人的技能、确认加为联系人：装好的 bot 记下每个技能的来源（.skills-from.json）", err, strings.Join(strings.Fields(string(from)), ""))
	if err == nil {
		put("templates/month.md", "## 本月\n")
		put("templates/week.md", "## 本周\n## 下周\n")
		var res map[string]any
		res, err = make_(map[string]any{"op": "open", "id": "weekly"})
		gaps, _ := json.Marshal(res["gaps"])
		if err == nil && (!strings.Contains(string(gaps), "多了 templates/month.md") || !strings.Contains(string(gaps), "改了 templates/week.md") || stage("weekly").SkillSources["weekly"] != src) {
			err = fmt.Errorf("gaps %s; sources %v", gaps, stage("weekly").SkillSources)
		}
		r.step("主人之后在本机改了这个技能（加了一个文件、改了一个）：维护时 op=open 的 gaps 说出多了哪个、改了哪个，草稿带着来源", err, string(gaps))
	}
	if err == nil {
		_, err = make_(map[string]any{"op": "spec", "id": "weekly", "spec": "## 目的\n周报\n\n## 第 2 版\n口气短一点。", "bot_json": def("weekly", "周报", []string{"memory_read"}), "soul": "你是周报，说话简短。"})
		if err == nil {
			err = confirmSpec()
		}
		var res map[string]any
		if err == nil {
			res, err = make_(map[string]any{"op": "generate", "id": "weekly"})
		}
		if err == nil && (stage("weekly").Stage == bots.StageTrial || !strings.Contains(checkOf(res), "templates/month.md")) {
			err = fmt.Errorf("stage %s check %s", stage("weekly").Stage, checkOf(res))
		}
		r.step("不跟上就再生成：检查不过，说技能少了来源里新加的文件", err, checkOf(res))
		if err == nil {
			res, err = make_(map[string]any{"op": "generate", "id": "weekly", "skills_from": map[string]string{"weekly": src}})
			if err == nil {
				err = waitStage("weekly", bots.StageProposed)
			}
			if err == nil {
				installed, err = confirmPage("weekly")
			}
			added, changed := bots.SkillDrift(src, filepath.Join(installed.Dir, "skills", "weekly"))
			if err == nil && len(added)+len(changed) > 0 {
				err = fmt.Errorf("after re-copy: added %v changed %v", added, changed)
			}
			r.step("skills_from 重新复制后检查通过、试跑全过，确认后装好的技能和主人本机的一样", err, fmt.Sprintf("v%d", installed.Version))
		}
	}
}
