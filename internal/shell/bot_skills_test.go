package shell

import (
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestBotSkillsPage(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1100, 780)
	b, err := s.App.NewContact(bots.DirectoryBot{Name: "文档助手", Soul: "撰写和审校文档", Skills: map[string]string{
		"doc-review": "---\nname: doc-review\ndescription: 核对材料中的信息和截图\n---\n\n先核对目录和版本号。",
	}})
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.App.Bots.Editor(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.Skills = []string{"skills/doc-review", "doc-review"}
	if err := s.App.SaveBotEditor(e); err != nil {
		t.Fatal(err)
	}
	for name, desc := range map[string]string{"weekly": "整理本周项目进展并生成周报", "translate": "翻译中英文技术文档"} {
		if _, err := s.App.CreateSkill(app.SkillPersonal, "", name, desc); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.profiles) > 0 })
	openBotPage(s, b.ID)
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v, %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() { until(t, tt, s, func() bool { return s.bots.dialog != nil && !s.bots.dialog.busy }) }
	shot(t, tt, "bot-skill-entry")
	click("管理 Bot 技能")
	ready()
	shot(t, tt, "bot-skills")
	if !tt.HasText("Bot 自带") || !tt.HasText("个人") || !tt.HasText("已选 1") {
		t.Fatal(tt.Texts())
	}
	click("已选")
	if tt.HasText("weekly") || !tt.HasText("doc-review") {
		t.Fatal(tt.Texts())
	}
	click("查看说明 doc-review")
	ready()
	if !tt.HasText("先核对目录和版本号。") {
		t.Fatal(tt.Texts())
	}
	shot(t, tt, "bot-skill-preview")
	click("收起说明 doc-review")
	click("停用技能 doc-review")
	click("全部")
	click("搜索技能")
	tt.Type("周报")
	tt.Frame()
	if !tt.HasText("weekly") || tt.HasText("translate") {
		t.Fatal(tt.Texts())
	}
	click("启用技能 weekly")
	click("保存")
	until(t, tt, s, func() bool { return s.bots.dialog == nil && !s.bots.loading })
	check := func() {
		bot, err := s.App.Bots.Get(b.ID)
		if err != nil || !slices.Equal(bot.Skills, []string{"weekly"}) {
			t.Fatalf("updated bot %v: %v", bot.Skills, err)
		}
	}
	check()
	tt.SetSize(760, 590)
	tt.Frame()
	click("管理 Bot 技能")
	ready()
	click("已选")
	if !tt.HasText("weekly") || tt.HasText("doc-review") {
		t.Fatal(tt.Texts())
	}
	shot(t, tt, "bot-skills-narrow")
	click("停用技能 weekly")
	click("取消")
	check()
}
