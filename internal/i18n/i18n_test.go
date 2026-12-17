package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLanguageResolution(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"en_US.UTF-8", "en"}, {" EN-gb ", "en"}, {"en@latin", "en"}, {"zh-Hant-TW", "zh"}, {"C", "zh"}, {"unknown", "zh"}, {"", "zh"},
	} {
		if got := Resolve(tc.input); got != tc.want {
			t.Errorf("%q: %s", tc.input, got)
		}
	}
}

func TestTranslationAndCounts(t *testing.T) {
	defer Set("zh")
	Set("en")
	if T("看板") != "Board" || T("没有这个词条") != "没有这个词条" {
		t.Fatal("translation or fallback")
	}
	for n, want := range map[int]string{0: "0 items", 1: "1 item", 2: "2 items"} {
		if got := N("%d 件事", n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
	if got := N("%d 个%s", 2, "小组"); got != "2 个小组" {
		t.Fatal(got)
	}
	Set("zh")
	if got := N("%d 件事", 1); got != "1 件事" || T("看板") != "看板" {
		t.Fatal(got)
	}
}

func TestLanguagePreference(t *testing.T) {
	defer Set("zh")
	root := t.TempDir()
	path := filepath.Join(root, "ui-language.json")
	if err := Load(root); err != nil || Preference() != System {
		t.Fatal(err, Preference())
	}
	original := []byte(`{"language":"zh","future":{"enabled":true}}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(root, "en"); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil || string(backup) != string(original) {
		t.Fatal("bad backup", err)
	}
	data, err := os.ReadFile(path)
	var fields map[string]any
	if err != nil || json.Unmarshal(data, &fields) != nil || fields["future"].(map[string]any)["enabled"] != true {
		t.Fatal(string(data), err)
	}
	Set("zh")
	if err := Load(root); err != nil || Language() != "en" {
		t.Fatal(err, Language())
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if Save(root, "zh") == nil || Language() != "en" {
		t.Fatal("malformed settings replaced")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
		t.Fatal("file changed", err)
	}
}
