package bots

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpecGaps(t *testing.T) {
	full := "## 目标\n客人按时到\n\n## 做法\n…\n\n## 怎么算做完\n预约存好、客人收到确认\n\n## 拿不准时\n以预约系统为准\n"
	if g := SpecGaps(full, Def{Triggers: []Trigger{{Kind: "chat"}}}); len(g) != 0 {
		t.Fatal(g)
	}
	sched := Def{Triggers: []Trigger{{Kind: "schedule"}}}
	if g := SpecGaps(full, sched); len(g) != 1 || !strings.Contains(g[0], "重复触发") {
		t.Fatal(g)
	}
	if g := SpecGaps(full+"\n## 重复触发\n做过的跳过\n", sched); len(g) != 0 {
		t.Fatal(g)
	}
	// A word in the body is not a heading.
	if g := SpecGaps("## 目的\n周报，写完算完成", Def{}); len(g) != 2 {
		t.Fatal(g)
	}
}

func TestSeedUpgradesUnchangedFirstPartySoul(t *testing.T) {
	for _, bot := range []struct {
		id, file, name string
		oldVersion     int
	}{
		{"maker", "testdata/loom-soul-v3.md", "Loom", 3},
		{"code", "testdata/mason-soul-v4.md", "Mason", 4},
	} {
		old, err := os.ReadFile(bot.file)
		if err != nil {
			t.Fatal(err)
		}
		_, shipped, err := FirstParty(bot.id)
		if err != nil {
			t.Fatal(err)
		}
		_, newBody := splitSoul(shipped)
		if strings.Contains(newBody, "主人") || strings.Contains(newBody, "用户") {
			t.Fatalf("%s: shipped SOUL still names the person", bot.id)
		}
		for _, tc := range []struct {
			name, soul string
			upgraded   bool
		}{
			{"unchanged", string(old), true},
			{"renamed", strings.Replace(string(old), "name: "+bot.name, "name: 小石头", 1), true},
			{"edited", string(old) + "\n- 说话再短一点。\n", false},
		} {
			t.Run(bot.id+"/"+tc.name, func(t *testing.T) {
				s := Store{Dir: t.TempDir(), Device: "local"}
				if err := s.Seed(); err != nil {
					t.Fatal(err)
				}
				cur, err := s.Get(bot.id)
				if err != nil {
					t.Fatal(err)
				}
				// as an older Alcove seeded it
				cur.Version = bot.oldVersion
				if _, err := s.Put(cur.Def, tc.soul); err != nil {
					t.Fatal(err)
				}
				if err := s.Seed(); err != nil {
					t.Fatal(err)
				}
				raw, _ := os.ReadFile(filepath.Join(s.Dir, bot.id, "SOUL.md"))
				got := string(raw)
				front, body := splitSoul(got)
				wantFront, _ := splitSoul(tc.soul)
				if front != wantFront {
					t.Fatalf("frontmatter changed: %q", front)
				}
				if (body == newBody) != tc.upgraded {
					t.Fatalf("upgraded=%v, SOUL:\n%s", body == newBody, got)
				}
			})
		}
	}
}
