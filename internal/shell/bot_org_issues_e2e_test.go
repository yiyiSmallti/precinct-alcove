package shell

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// TestBotOrgIssuesE2E: a bot whose bot.json takes the organisation's code
// Issues of some repositories (orgIssues.repos) says so where its owner
// decides about it, in plain words: the add-contact page of its package,
// its settings pane, and its editor's 权限; with whether the
// organisation's policy (alcove_bots.member_bots_take_code_issues) lets it
// take them on this device now.
//
// Ways this could pass while the window is wrong: the line is there but
// off the screen or under another (the screenshots are the proof, read
// them); the pane shows the patterns whatever the policy says (it must
// say 现在不接 until the policy is on, and stop saying it after).
func TestBotOrgIssuesE2E(t *testing.T) {
	// A: the bot, exported as its owner shares it.
	sA, _ := newShell(t)
	b, err := sA.App.PutBot(bots.Def{ID: "agui", Name: "阿桂", Signature: "写 gxqt 的应用", Source: bots.SourceSelf, Home: sA.App.Identity.ID,
		Triggers: []bots.Trigger{{Kind: "chat"}}, OrgIssues: &bots.OrgIssues{Repos: []string{"gxqt*", "acme/tools"}}}, "# 阿桂\n\n写 gxqt 的应用。\n")
	if err != nil {
		t.Fatalf("PutBot: %v", err)
	}
	// An imported bot comes with a trial example, as one shared for real does.
	ex := filepath.Join(b.Dir, "examples")
	if err := os.MkdirAll(ex, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ex, "hello.md"), []byte("---\ntrigger: chat\ninput: 你好\nexpect: gxqt\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pkg, name, err := sA.App.ExportBot("agui")
	if err != nil {
		t.Fatalf("ExportBot: %v", err)
	}
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, pkg, 0o600); err != nil {
		t.Fatal(err)
	}

	// B imports it from the sidebar.
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	s.PickBotFile = func() (string, error) { return file, nil }
	shot := func(name string) {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if out := os.Getenv("ALCOVE_SCREENS"); out != "" {
			f, err := os.Create(filepath.Join(out, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
	}
	has := func(what string) {
		t.Helper()
		if !tt.HasText(what) {
			t.Fatalf("%q is not on the screen: %q", what, tt.Texts())
		}
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })
	tt.Frame()
	// The sidebar's 添加 Bot opens a menu; importing a .alcovebot is one of its items.
	if err := tt.Click("添加 Bot"); err != nil {
		t.Fatalf("click 添加 Bot: %v; on screen: %q", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("从 .alcovebot 文件导入 Bot"); err != nil {
		t.Fatalf("choose 导入 Bot: %v; on screen: %q", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.page == pageBotImport && len(s.bots.imports) == 1 && !s.bots.importing })
	tt.Frame()
	has("可接组织代码 Issue")
	has("gxqt*、acme/tools")
	shot("org-issues-1-add-contact")

	if err := tt.Click("加为联系人"); err != nil {
		t.Fatalf("click 加为联系人: %v", err)
	}
	until(t, tt, s, func() bool {
		_, ok := s.bots.profiles[s.App.Identity.ID+"/agui"]
		return s.bots.confirming == "" && !s.bots.loading && ok && s.page == botPage(s.App.Identity.ID, "agui")
	})
	tt.Frame()
	boardClick(t, tt, "设定")
	has("可接组织代码 Issue")
	has("gxqt*、acme/tools（组织策略没开，现在不接）")
	shot("org-issues-2-pane-policy-off")

	// The organisation's policy arrives with the switch on (the cloister
	// plugin writes it as Cloister sends it).
	pol, _ := json.Marshal(map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"},
		"alcove_bots": map[string]any{"member_bots_take_code_issues": true}})
	if err := s.App.Sidecars.Settings.Write(sidecar.PolicyNS, pol); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		return !s.bots.loading && s.bots.profiles[s.App.Identity.ID+"/agui"].OrgIssuesOn
	})
	tt.Frame()
	has("gxqt*、acme/tools")
	for _, x := range tt.Texts() {
		if strings.Contains(x, "现在不接") {
			t.Fatalf("the pane still says %q with the policy on", x)
		}
	}
	shot("org-issues-3-pane-policy-on")

	if err := tt.Click("编辑设定与记忆"); err != nil {
		t.Fatalf("click 编辑设定与记忆: %v", err)
	}
	until(t, tt, s, func() bool {
		return s.bots.dialog != nil && !s.bots.dialog.busy && s.bots.dialog.page.Editor.Bot.ID == "agui"
	})
	if err := tt.Click("权限"); err != nil {
		t.Fatalf("click 权限: %v", err)
	}
	tt.Frame()
	has("可接组织代码 Issue：gxqt*、acme/tools")
	shot("org-issues-4-editor")
}
