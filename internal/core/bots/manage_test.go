package bots

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBotEditorPreservesConfig(t *testing.T) {
	s := Store{Dir: t.TempDir(), Device: "local"}
	if err := s.Seed(); err != nil {
		t.Fatal(err)
	}
	e, err := s.Editor("code")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.Dir, "bot.json")
	raw := strings.Replace(string(e.revision), "{", `{"future":9007199254740993,`, 1)
	raw = strings.Replace(raw, `"hands": {`, `"hands": {"next":true,`, 1)
	raw = strings.Replace(raw, `"kind": "chat"`, `"kind": "chat","extra":42`, 1)
	if err = os.WriteFile(p, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveEditor(e); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	e, err = s.Editor("code")
	if err != nil {
		t.Fatal(err)
	}
	e.Raw = "新的人设"
	e.Hands.Executors = nil
	e.MCPOff = []string{"search"}
	b, err := s.SaveEditor(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Hands.Executors) > 0 || !strings.Contains(b.Soul, "新的人设") {
		t.Fatal(b)
	}
	data, _ := os.ReadFile(p)
	backup, _ := os.ReadFile(p + ".bak")
	if string(backup) != raw || !json.Valid(data) || !strings.Contains(string(data), "9007199254740993") || !strings.Contains(string(data), "extra") || !strings.Contains(string(data), "next") {
		t.Fatal(string(data))
	}
}
func TestBotNotesUndo(t *testing.T) {
	s := Store{Dir: t.TempDir(), Device: "local"}
	if err := s.Seed(); err != nil {
		t.Fatal(err)
	}
	var n OwnerNotes
	edit := func(act string, id int, text string) {
		var err error
		n, err = s.ChangeNote("code", n.Revision, act, id, text)
		if err != nil {
			t.Fatal(err)
		}
	}
	edit("添加", 0, "甲")
	edit("添加", 0, "甲")
	edit("整理", 0, "")
	edit("编辑", 1, "乙")
	if _, err := s.ChangeNote("code", n.Revision, "撤销", 1, ""); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	edit("撤销", 3, "")
	if len(n.Entries) != 2 || n.Entries[0].Text != "乙" {
		t.Fatal(n)
	}
	edit("忘记", 1, "")
	if strings.Contains(n.Context(), "乙") {
		t.Fatal(n)
	}
	edit("撤销", 6, "")
	n, err := s.Notes("code")
	if err != nil || !strings.Contains(n.Context(), "乙") {
		t.Fatal(err, n)
	}
}
func TestBotDirectory(t *testing.T) {
	root := t.TempDir()
	write := func(p, txt string) {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(txt), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("workspace/SOUL.md", "负责写作")
	write("workspace/IDENTITY.md", "- **Name:** 编辑")
	write("workspace/skills/write/SKILL.md", "先列提纲")
	write("workspace/memory/notes.md", "周一交稿")
	write("workspace/config.yaml", "api_key: should-not-copy")
	src, err := ReadDirectory(root)
	if err != nil || src.Name != "编辑" || len(src.Skills) != 1 {
		t.Fatal(err, src)
	}
	s := Store{Dir: t.TempDir(), Device: "test"}
	b, err := s.CreateFrom("writer", src)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Notes(b.ID)
	if err != nil || len(n.Entries) != 1 {
		t.Fatal(err, n)
	}
	if _, err = os.Stat(filepath.Join(b.Dir, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	write("workspace/USER.md", "token: do-not-copy")
	if _, err := ReadDirectory(root); err == nil {
		t.Fatal("credential copied")
	}
	write("SOUL.md", "Hermes")
	write("memories/MEMORY.md", "偏好")
	hermes, err := ReadDirectory(root)
	if err != nil || hermes.Soul != "Hermes" || len(hermes.Notes) != 1 {
		t.Fatal(err, hermes)
	}
}
func TestBotRoomAddress(t *testing.T) {
	r := Room{Members: []Member{{"a", "Ben"}, {"b", "Ben Lin"}, {"c", "编辑"}}}
	for input, want := range map[string]string{"@ben lin, @编辑！": "bc", "\x60@Ben\x60\n> @编辑\n@Ben Lin": "b", "\x60\x60\x60\n@Ben\n\x60\x60\x60\nx@Ben.com “@编辑”": "a", "@Ben @Ben": "a", "交给@编辑请复核": "a", "，@编辑请复核": "c", "@everyone": "abc"} {
		got, err := r.Recipients(input)
		var ids string
		for _, m := range got {
			ids += m.ID
		}
		if ids != want || err != nil {
			t.Fatalf("%s got %v %v", input, got, err)
		}
	}
	if got, err := r.Recipients("@everyone"); err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	if _, err := r.Recipients("@陌生人"); err == nil {
		t.Fatal("unknown recipient")
	}
}

func TestRoomIndexRecipients(t *testing.T) {
	r := Room{Members: []Member{{IndexID, "小助手"}, {"a", "Ben"}}}
	ids := func(list []Member) (out string) {
		for _, m := range list {
			out += m.ID + ","
		}
		return out
	}
	if got, err := r.Recipients("大家好"); err != nil || ids(got) != IndexID+"," {
		t.Fatal("Index does not answer by default", got, err)
	}
	if got, err := r.Recipients("@Ben 看看"); err != nil || ids(got) != "a," {
		t.Fatal("named member did not answer", got, err)
	}
	if got, err := r.Recipients("@小助手 看看"); err != nil || ids(got) != IndexID+"," {
		t.Fatal("Index by name", got, err)
	}
	if got, err := r.Recipients("@所有人 看看"); err != nil || ids(got) != IndexID+",a," {
		t.Fatal("@所有人", got, err)
	}
	r.All = true
	if got, err := r.Recipients("大家好"); err != nil || ids(got) != IndexID+",a," {
		t.Fatal("everyone replies", got, err)
	}
	r.All = false
	r.Members = r.Members[1:]
	if got, err := r.Recipients("大家好"); err != nil || ids(got) != "a," {
		t.Fatal("without Index the first member answers", got, err)
	}
}

// 所有人 and everyone both reach everyone, whatever language the window is
// in; English runs on into punctuation without a space.
func TestRoomEveryoneBothLanguages(t *testing.T) {
	r := Room{Members: []Member{{IndexID, "小助手"}, {"a", "Ben"}}}
	ids := func(list []Member) (out string) {
		for _, m := range list {
			out += m.ID + ","
		}
		return out
	}
	for _, text := range []string{"@所有人 看看", "@everyone please look", "hello @everyone, thanks", "做完了 @everyone"} {
		if got, err := r.Recipients(text); err != nil || ids(got) != IndexID+",a," {
			t.Fatalf("%s got %v %v", text, got, err)
		}
	}
	// A member whose name merely starts with everyone is still that member.
	r.Members = append(r.Members, Member{"b", "everyoney"})
	if got, err := r.Recipients("@everyoney 你好"); err != nil || ids(got) != "b," {
		t.Fatalf("longer name should win: %v %v", got, err)
	}
}

func TestBotMergePreviewAndUndo(t *testing.T) {
	s := Store{Dir: t.TempDir(), Device: "test"}
	b, err := s.CreateFrom("scribe", DirectoryBot{Name: "记录员", Soul: "记事", Notes: []string{"周一开会", "开会时间九点", "周二复盘"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeNote(b.ID, 3, "合并", 0, `{"ids":[1,1],"text":"周一"}`); err == nil {
		t.Fatal("accepted duplicate ids")
	}
	n, err := s.ChangeNote(b.ID, 3, "合并", 0, `{"ids":[1,2],"text":"周一九点开会"}`)
	if err != nil || len(n.Entries) != 2 || n.Entries[0].Text != "周二复盘" {
		t.Fatal(n, err)
	}
	n, err = s.ChangeNote(b.ID, n.Revision, "撤销", 4, "")
	if err != nil || len(n.Entries) != 3 || n.Entries[1].Text != "开会时间九点" {
		t.Fatal(n, err)
	}
}

func TestBotImportProfiles(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"workspace", "workspace-agent", "workspace/agent", "profiles/assistant", "private"} {
		if err := os.MkdirAll(filepath.Join(root, path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path, "SOUL.md"), []byte(path), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ImportFolders(root)
	if err != nil || len(list) != 4 {
		t.Fatal(list, err)
	}
	for _, folder := range list {
		b, err := ReadDirectory(folder)
		if err != nil || b.Soul == "private" || b.Soul == "" {
			t.Fatal(b, err)
		}
	}
}

func TestBotImportHomes(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{".clawdbot", "custom/profiles/work"} {
		if err := os.MkdirAll(filepath.Join(home, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	none := func(string) string { return "" }
	if got := ImportHomes(home, none); len(got) != 1 || got[0] != filepath.Join(home, ".clawdbot") {
		t.Fatal(got)
	}
	env := func(k string) string {
		return map[string]string{"HERMES_HOME": filepath.Join(home, "custom", "profiles", "work")}[k]
	}
	if got := ImportHomes(home, env); len(got) != 2 || got[1] != filepath.Join(home, "custom") {
		t.Fatal(got)
	}
}

func TestBotTemplates(t *testing.T) {
	s := Store{Dir: t.TempDir(), Device: "test"}
	names := map[string]bool{}
	for i, tpl := range Templates {
		if names[tpl.Name] || tpl.Purpose == "" || (tpl.Cron == "") != (tpl.When == "") || (tpl.Cron == "") != (tpl.Task == "") {
			t.Fatal(tpl)
		}
		names[tpl.Name] = true
		b, err := s.CreateFrom(fmt.Sprintf("t%d", i), DirectoryBot{Name: tpl.Name, Soul: tpl.Soul(), Schedule: tpl.Routine()})
		if err != nil {
			t.Fatal(tpl.Name, err)
		}
		if want := 2 + len(tpl.Routine()); len(b.Triggers) != want {
			t.Fatal(tpl.Name, b.Triggers)
		}
	}
}
