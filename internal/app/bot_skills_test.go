package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestBotSkillOptionsMatchContext(t *testing.T) {
	a := newSkillsApp(t)
	defer a.Close()
	b, err := a.NewContact(bots.DirectoryBot{Name: "审稿", Soul: "核对材料", Skills: map[string]string{"review": "自带的校对规范"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"review", "shared", "off"} {
		dir, err := a.CreateSkill(SkillPersonal, "", name, "个人技能-"+name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "off" {
			if err := a.SetSkillEnabled(SkillPersonal, "", dir, name, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	other, err := a.NewContact(bots.DirectoryBot{Name: "编辑", Soul: "整理资料"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := a.Bots.Editor(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.Skills = []string{"skills/review", "review", "off", "missing"}
	if err := a.SaveBotEditor(e); err != nil {
		t.Fatal(err)
	}
	p, err := a.BotSettingsPage(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]Skill{}
	for _, sk := range p.SkillOptions {
		if _, found := options[sk.Name]; found {
			t.Fatalf("duplicate option %q", sk.Name)
		}
		options[sk.Name] = sk
	}
	if s := options["review"]; !s.Enabled || s.Scope != SkillBot || s.Description != "自带的校对规范" {
		t.Fatal(s)
	}
	if s := options["shared"]; !s.Enabled || s.Scope != SkillPersonal {
		t.Fatal(s)
	}
	for _, name := range []string{"off", "missing"} {
		if sk, ok := options[name]; !ok || sk.Enabled {
			t.Fatal(name, sk)
		}
	}
	if ctx := a.botContext(p.Bot); strings.Count(ctx, "自带的校对规范") != 1 || strings.Contains(ctx, "个人技能") {
		t.Fatal(ctx)
	}
	if profile, ok := a.BotProfile(b.ID); !ok || len(profile.Skills) != 3 {
		t.Fatal("duplicate profile entry", profile.Skills)
	}
	p.Editor.Skills = []string{"shared"}
	if err = a.SaveBotEditor(p.Editor); err != nil {
		t.Fatal(err)
	}
	infos, err := a.BotInfos()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{b.ID, other.ID} {
		found := false
		for _, info := range infos {
			if info.ID != id {
				continue
			}
			found = true
			if strings.Contains(info.Persona, "个人技能-shared") != (id == b.ID) || strings.Contains(info.Persona, "自带的校对规范") {
				t.Fatalf("wrong skill context for %s: %q", id, info.Persona)
			}
		}
		if !found {
			t.Fatalf("no bot %s", id)
		}
	}
	// A damaged private copy cannot silently fall back to the personal skill.
	if err := os.Remove(filepath.Join(b.Dir, "skills", "review", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	b.Skills = []string{"review"}
	if ctx := a.botContext(b); strings.Contains(ctx, "个人技能-review") {
		t.Fatal(ctx)
	}
}

func TestBotSkillContextLimit(t *testing.T) {
	a := newSkillsApp(t)
	defer a.Close()
	b, err := a.NewContact(bots.DirectoryBot{Name: "小助手", Soul: "整理材料", Skills: map[string]string{"large": "较长的说明", "short": "保留这份说明"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dir, "skills", "large", "SKILL.md"), []byte(strings.Repeat("a", botContextLimit+1)), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := a.BotSettingsPage(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if skipped := p.SkippedSkills(); len(skipped) != 1 || skipped[0] != "large" {
		t.Fatal(skipped)
	}
	if ctx := a.botContext(p.Bot); strings.Contains(ctx, "技能 large") || !strings.Contains(ctx, "保留这份说明") {
		t.Fatal(len(ctx))
	}
}
