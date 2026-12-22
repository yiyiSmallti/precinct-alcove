package app

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/iui"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestBuiltinSkillsReachRuntimes(t *testing.T) {
	a := newSkillsApp(t)
	names := func(prof string) string {
		dirs, err := a.pluginSkillDirList(prof, false, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range termsess.RuntimeSkills(dirs...) {
			out = append(out, c.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names("personal"); got != "intelligent-ui" {
		t.Fatalf("a conversation gets %q", got)
	}
	// A bot's reply may end up in a chat app that cannot draw a block.
	if got := names("daily"); got != "" {
		t.Fatalf("a bot's brain gets %q", got)
	}
	dirs, read, err := a.pluginSkillRoots("personal", false)
	if err != nil || dirs == "" || dirs != read {
		t.Fatalf("a native executor gets %q and may read %q: %v", dirs, read, err)
	}

	list, err := a.Skills("")
	if err != nil || len(list) != 1 || list[0].Plugin != BuiltinSkills || !list[0].Enabled || list[0].Description == "" || len(list[0].Problems) > 0 {
		t.Fatalf("listed as %+v, %v", list, err)
	}
	if root := a.SkillRoot(SkillPlugin, BuiltinSkills, ""); filepath.Dir(list[0].Dir) != root {
		t.Fatalf("%q is not in %q", list[0].Dir, root)
	}
	if err := a.SetSkillEnabled(SkillPlugin, BuiltinSkills, list[0].Dir, list[0].Name, false); err != nil {
		t.Fatal(err)
	}
	if got := names("personal"); got != "" {
		t.Fatalf("turned off and still there: %q", got)
	}
	if err := a.SetSkillEnabled(SkillPlugin, BuiltinSkills, list[0].Dir, list[0].Name, true); err != nil {
		t.Fatal(err)
	}
	s, _ := a.Settings()
	s.Chat.PlainFigures = true
	if err := a.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if got := names("personal"); got != "" {
		t.Fatalf("figures are shown as text, yet a conversation gets %q", got)
	}
}

// What the skill shows a model has to run, and every component it names has
// to be one.
func TestIntelligentUISkillIsTrue(t *testing.T) {
	raw, err := builtinSkillFiles.ReadFile("builtinskills/intelligent-ui/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	example := regexp.MustCompile("(?s)```ui\n(.*?)```").FindStringSubmatch(text)
	if example == nil {
		t.Fatal("no example")
	}
	p, err := iui.New()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := p.Update(example[1], false); err != nil || r.Error != "" || len(r.Tree) != 3 {
		t.Fatalf("the example leaves %d parts, %q, %v", len(r.Tree), r.Error, err)
	}
	seen := map[string]bool{"Item": true}
	for _, m := range regexp.MustCompile(`<([A-Z]\w+)`).FindAllStringSubmatch(text, -1) {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		p, _ := iui.New()
		src := "<" + m[1] + ` label="甲" />`
		if m[1] == "Svg" {
			src = `<Svg viewBox="0 0 1 1" />`
		}
		if r, err := p.Update(src, false); err != nil || r.Error != "" {
			t.Errorf("%s: %q, %v", m[1], r.Error, err)
		}
	}
	if len(seen) < 25 {
		t.Fatalf("read only %d components", len(seen))
	}
}
