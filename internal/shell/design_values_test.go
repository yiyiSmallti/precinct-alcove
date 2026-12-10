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
	var reason bool
	for _, f := range findings {
		if f.Rule == designlint.RuleReason {
			reason = true
		}
	}
	if !reason {
		t.Fatalf("want design-value-reason finding, got %v", findings)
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
	allow := map[string]bool{first[0].AllowKey(): true}
	second, err := designlint.Check(dir, allow)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 0 {
		t.Fatalf("allowlisted old code should not be reported, got %v", second)
	}
}

func TestDesignLintFlagsOffScaleNumbers(t *testing.T) {
	src := "package x\n\nfunc f() {\n\tgap(7)\n\tfont(99)\n\trad(5)\n}\n"
	// Real calls go through selector methods; build them directly.
	src = "package x\n\ntype e struct{}\nfunc (e) Gap(float32) {}\nfunc (e) FontSize(float32) {}\nfunc (e) Radius(float32) {}\nfunc f(el e) { el.Gap(7); el.FontSize(99); el.Radius(5) }\n"
	dir := writeTempGo(t, "nums.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, f := range findings {
		rules[f.Rule] = true
	}
	for _, want := range []string{designlint.RuleSpacing, designlint.RuleFontSize, designlint.RuleRadius} {
		if !rules[want] {
			t.Fatalf("want %s finding, got %v", want, findings)
		}
	}
}

func TestDesignLintOnScaleNumbersPass(t *testing.T) {
	src := "package x\n\ntype e struct{}\nfunc (e) Gap(float32) {}\nfunc (e) FontSize(float32) {}\nfunc (e) Radius(float32) {}\nfunc f(el e) { el.Gap(8); el.FontSize(12.5); el.Radius(8) }\n"
	dir := writeTempGo(t, "nums.go", src)
	findings, err := designlint.Check(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("on-scale values should pass, got %v", findings)
	}
}

// TestDesignValuesShell is the gate: every non-test file in this package
// must use palette tokens and on-scale numbers, except the grandfathered
// entries in design-values-allowlist.txt (file + line content).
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
		t.Logf("wrote %d allowlist entries to %s", len(all), allowPath)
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
		b.WriteString("design values outside palette/scales (fix the value, use a token, or add // design-value: <reason>):\n")
		for _, f := range findings[:min(len(findings), 50)] {
			b.WriteString(f.String() + "\n")
		}
		if len(findings) > 50 {
			b.WriteString("... more\n")
		}
		t.Fatal(b.String())
	}
}
