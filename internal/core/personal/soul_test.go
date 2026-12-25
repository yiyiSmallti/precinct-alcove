package personal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The built-in default is used when there is no file, a file the user wrote
// is kept byte for byte, and an old default already saved as a file is left
// untouched.
func TestSoulDefaultAndCustom(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	got, err := s.Soul()
	if err != nil {
		t.Fatal(err)
	}
	if got.Custom || got.Raw != DefaultSoul() || got.Name != DefaultName {
		t.Fatalf("default soul = %+v", got)
	}

	custom := "---\nname: 小砚\n---\n\n你是小砚。"
	if err := s.SetSoul(custom); err != nil {
		t.Fatal(err)
	}
	got, err = s.Soul()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Custom || strings.TrimSpace(got.Raw) != custom || got.Name != "小砚" || !strings.Contains(got.Text, "你是小砚。") {
		t.Fatalf("custom soul = %+v", got)
	}

	old := "# 我的砚台\n\n旧默认被存成了文件。\n"
	if err := os.WriteFile(filepath.Join(s.Dir, "SOUL.md"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = s.Soul()
	if err != nil || !got.Custom || got.Raw != old {
		t.Fatalf("saved file was changed: %+v %v", got, err)
	}
}
