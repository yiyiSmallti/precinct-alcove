package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/tools/designlint"
)

func writeTempGo(t *testing.T, name, src string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func findRule(findings []designlint.Finding, rule string) (designlint.Finding, bool) {
	for _, f := range findings {
		if f.Rule == rule {
			return f, true
		}
	}
	return designlint.Finding{}, false
}

func TestDesignLintFlagsHardcodedColor(t *testing.T) {
	dir := writeTempGo(t, "bad.go", "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar c = ui.RGB(12, 34, 56)\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Rule != designlint.RuleColor {
		t.Fatalf("want one design-color finding, got %v", findings)
	}
	if got := findings[0].String(); !strings.Contains(got, "bad.go:5") || !strings.Contains(got, "12") || !strings.Contains(got, "palette") {
		t.Fatalf("finding should name file, line, value and token: %s", got)
	}
}

func TestDesignLintAllowsReasonedValue(t *testing.T) {
	dir := writeTempGo(t, "ok.go", "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar c = ui.RGB(12, 34, 56) // design-value: sits on a photo\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("reasoned design-value should pass, got %v", findings)
	}
}

func TestDesignLintRejectsReasonlessValue(t *testing.T) {
	dir := writeTempGo(t, "bad.go", "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar c = ui.RGB(12, 34, 56) // design-value:\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findRule(findings, designlint.RuleReason); !ok {
		t.Fatalf("want design-value-reason finding, got %v", findings)
	}
}

func TestDesignLintTrailingCommentDoesNotCoverNextLine(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar a = ui.RGB(1, 2, 3) // design-value: sits on a photo\nvar b = ui.RGB(4, 5, 6)\n"
	dir := writeTempGo(t, "t.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Line != 6 || findings[0].Rule != designlint.RuleColor {
		t.Fatalf("a trailing comment must not cover the next line; want one finding at line 6, got %v", findings)
	}
}

func TestDesignLintStandaloneCommentCoversOnlyNextLine(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\n// design-value: sits on a photo\nvar a = ui.RGB(1, 2, 3)\nvar b = ui.RGB(4, 5, 6)\n"
	dir := writeTempGo(t, "s.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Line != 7 || findings[0].Rule != designlint.RuleColor {
		t.Fatalf("a standalone comment must cover only the next line; want one finding at line 7, got %v", findings)
	}
}

func TestDesignLintMultilineChainTargetsMethodLine(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nfunc f(c *ui.Context) {\n\tui.Row(c).\n\t\tGap(7)\n}\n"
	dir := writeTempGo(t, "chain.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Line != 7 || findings[0].Rule != designlint.RuleSpacing {
		t.Fatalf("a chained call belongs to its method's line (7); got %v", findings)
	}
}

func TestDesignLintColorCompositeLiteral(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar c = ui.Color{R: 1, G: 2, B: 3}\n"
	dir := writeTempGo(t, "c.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Rule != designlint.RuleColor || findings[0].Line != 5 {
		t.Fatalf("want a ui.Color literal finding at line 5, got %v", findings)
	}
}

func TestDesignLintFlagsOffScaleNumbers(t *testing.T) {
	src := "package x\n" +
		"\n" +
		"import \"github.com/egoist/mygo/ui\"\n" +
		"\n" +
		"func f(c *ui.Context) {\n" +
		"\tui.Row(c).Gap(7)\n" +
		"\tui.Text(c, \"x\").FontSize(99)\n" +
		"\tui.Column(c).Radius(5)\n" +
		"}\n"
	dir := writeTempGo(t, "nums.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		rule, value, need string
		line              int
	}{
		{designlint.RuleSpacing, "7", "8", 6},
		{designlint.RuleFontSize, "99", "22", 7},
		{designlint.RuleRadius, "5", "radS", 8},
	}
	for _, c := range cases {
		f, ok := findRule(findings, c.rule)
		if !ok {
			t.Fatalf("want %s finding, got %v", c.rule, findings)
		}
		if f.Value != c.value || f.Line != c.line || !strings.Contains(f.Suggestion, c.need) {
			t.Fatalf("%s: want value %q at line %d suggesting %q, got %s", c.rule, c.value, c.line, c.need, f)
		}
	}
}

func TestDesignLintOnScaleNumbersPass(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nfunc f(c *ui.Context) {\n\tui.Row(c).Gap(8)\n\tui.Text(c, \"x\").FontSize(12.5)\n\tui.Column(c).Radius(8)\n}\n"
	dir := writeTempGo(t, "nums.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("on-scale values should pass, got %v", findings)
	}
}

// TestDesignLintColumnWidth: a page's column takes its width from the
// column token. A block that brings its own width is off the line the words,
// the work's blocks, the cards and the composer share.
func TestDesignLintColumnWidth(t *testing.T) {
	src := "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nfunc f(c *ui.Context) {\n" +
		"\tui.Column(c).Width(720)\n" +
		"\tui.Column(c).Padding(8, 8).Gap(4).MaxWidth(760)\n" +
		"\tui.Column(c).Width(colW)\n" +
		"\tui.Text(c, \"x\").MaxWidth(680)\n" +
		"\tui.Column(c).Width(280)\n" +
		"}\n"
	dir := writeTempGo(t, "col.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, f := range findings {
		if f.Rule != designlint.RuleColumn {
			continue
		}
		lines = append(lines, f.Line)
	}
	if len(lines) != 2 || lines[0] != 6 || lines[1] != 7 {
		t.Fatalf("a page column's literal width should be a layout-column finding on lines 6 and 7, got %v", findings)
	}
}

func TestDesignLintRejectsSymbolsDrawnAsText(t *testing.T) {
	cases := map[string]string{
		"emoji":   "package x\n\nvar s = \"⏰ 提醒\"\n",
		"check":   "package x\n\nvar s = \"✓ 买牛奶\"\n",
		"cross":   "package x\n\nvar s = \"✗ 失败\"\n",
		"warning": "package x\n\nvar s = \"⚠️ 已逾期\"\n",
		"chevron": "package x\n\nvar s = \"详情 ▸\"\n",
		"arrow":   "package x\n\nvar s = \"在 GitHub 打开 ↗\"\n",
	}
	for name, src := range cases {
		dir := writeTempGo(t, "bad.go", src)
		findings, err := designlint.Check(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := findRule(findings, designlint.RuleSymbol); !ok {
			t.Fatalf("%s: a symbol in a UI string should be a ui-symbol finding, got %v", name, findings)
		}
	}
}

func TestDesignLintAllowsArrowsAndShortcutKeysInStrings(t *testing.T) {
	// An arrow between two names and the keys of a shortcut are text, not
	// icons: they read as text at any size and color.
	dir := writeTempGo(t, "ok.go", "package x\n\nvar s = \"feature/greet → main\"\nvar k = \"↑↓ 选择 · Tab 或 ↵ 填入 · ⌘S 保存\"\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("arrows in prose and shortcut keys are text, got %v", findings)
	}
}

func TestDesignLintRejectsInternalWords(t *testing.T) {
	cases := map[string]string{
		"worktree":    "package x\n\nvar s = \"这个任务的 worktree 有未合并的改动\"\n",
		"工作树":         "package x\n\nvar s = \"工作树 feat/x\"\n",
		"poteto-mode": "package x\n\nvar s = \"poteto-mode 已开\"\n",
		"pstack":      "package x\n\nvar s = \"@precinct/pstack 在跑\"\n",
		"调参":          "package x\n\nvar s = \"调参\"\n",
		"签名索引":        "package x\n\nvar s = \"从签名索引浏览\"\n",
		"星核":          "package x\n\nvar s = \"思考强度：星核\"\n",
		"gitea":       "package x\n\nvar s = \"Gitea 上读不到这个 PR\"\n",
		"基线版本":        "package x\n\nvar s = \"基线版本 abc1234\"\n",
		"写回版本":        "package x\n\nvar s = \"写回版本已经改好\"\n",
		"ticket":      "package x\n\nvar s = \"这个 Ticket 还没关\"\n",
		"最近会话":        "package x\n\nvar s = \"最近会话里有三个任务\"\n",
		"version":     "package x\n\nvar s = \"最新 0.1.0-alpha.0\"\n",
	}
	for name, src := range cases {
		dir := writeTempGo(t, "words.go", src)
		findings, err := designlint.Check(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := findRule(findings, designlint.RuleWord); !ok {
			t.Fatalf("%s: an internal word in a UI string should be a ui-word finding, got %v", name, findings)
		}
	}
}

func TestDesignLintAllowsReasonedInternalWord(t *testing.T) {
	// A word a line must keep says why, on the line or above it.
	dir := writeTempGo(t, "kept.go",
		"package x\n\nvar a = \"worktree.commit\" // ui-word: a protocol op the plugin calls\n\n// ui-word: the plugin's own package name\nvar b = \"@precinct/pstack\"\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("a reasoned internal word should pass, got %v", findings)
	}
}

func TestDesignLintRejectsReasonlessInternalWord(t *testing.T) {
	dir := writeTempGo(t, "reasons.go", "package x\n\nvar s = \"worktree\" // ui-word:\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findRule(findings, designlint.RuleReason); !ok {
		t.Fatalf("`ui-word:` with no reason should be a design-value-reason finding, got %v", findings)
	}
}

func TestDesignLintIgnoresWordsInCode(t *testing.T) {
	// Import paths and struct tags name code: a user never reads them.
	dir := writeTempGo(t, "code.go",
		"package x\n\nimport \"github.com/example/worktree\"\n\ntype T struct {\n\tWorktree string `json:\"worktree\"`\n}\n\nvar _ = worktree.X\n")
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findRule(findings, designlint.RuleWord); ok {
		t.Fatalf("a word in an import path or a struct tag is code, got %v", findings)
	}
}

func TestDesignLintAllowlistedOldCodePasses(t *testing.T) {
	dir := writeTempGo(t, "old.go", "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar c = ui.Hex(\"#112233\")\n")
	first, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 {
		t.Fatalf("want one finding first, got %v", first)
	}
	allow := map[string]int{first[0].AllowKey(): 1}
	second, err := designlint.Check(dir, allow)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 0 {
		t.Fatalf("allowlisted old code should not be reported, got %v", second)
	}
}

func TestDesignLintAllowlistCountBlocksCopies(t *testing.T) {
	dir := writeTempGo(t, "copy.go", "package x\n\nimport \"github.com/egoist/mygo/ui\"\n\nvar _ = ui.RGB(1, 2, 3)\nvar _ = ui.RGB(1, 2, 3)\n")
	all, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("want two identical findings, got %v", all)
	}
	key := all[0].AllowKey()
	// Recorded once: the copied second line must be reported.
	got, err := designlint.Check(dir, map[string]int{key: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Rule != designlint.RuleColor {
		t.Fatalf("a copy beyond the recorded count must be reported, got %v", got)
	}
	// Recorded twice: clean.
	got2, err := designlint.Check(dir, map[string]int{key: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 0 {
		t.Fatalf("count matching the code should be clean, got %v", got2)
	}
}

func TestDesignLintStaleAllowlistEntry(t *testing.T) {
	dir := writeTempGo(t, "s.go", "package x\n\nvar _ = 1\n")
	fake := "s.go\tvar old = ui.RGB(9, 9, 9)"
	got, err := designlint.Check(dir, map[string]int{fake: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Rule != designlint.RuleStale {
		t.Fatalf("an allowlist entry the code no longer matches must be reported stale, got %v", got)
	}
}

// TestDesignValuesShell is the gate: every non-test file in this package
// must use palette tokens and on-scale numbers, except the grandfathered
// entries in design-values-allowlist.txt (file + line content + count).
// Regenerate the allowlist with DESIGNLINT_UPDATE=1 go test ./internal/shell/ -run TestDesignValuesShell
func TestDesignValuesShell(t *testing.T) {
	const allowPath = "design-values-allowlist.txt"
	if os.Getenv("DESIGNLINT_UPDATE") == "1" {
		all, err := designlint.Check(".", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(allowPath, []byte(designlint.AllowlistContent(all)), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote allowlist with %d findings to %s", len(all), allowPath)
		return
	}
	data, err := os.ReadFile(allowPath)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate with DESIGNLINT_UPDATE=1 go test ./internal/shell/ -run TestDesignValuesShell)", allowPath, err)
	}
	findings, err := designlint.Check(".", designlint.ParseAllowlist(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) > 0 {
		var b strings.Builder
		b.WriteString("design values outside palette/scales (fix the value, use a token, add // design-value: <reason>, or update the allowlist):\n")
		for _, f := range findings[:min(len(findings), 50)] {
			b.WriteString(f.String() + "\n")
		}
		if len(findings) > 50 {
			b.WriteString("... more\n")
		}
		t.Fatal(b.String())
	}
}
