package android_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	javaString = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"`)
	translated = regexp.MustCompile(`\btr\(\s*("(?:[^"\\\n]|\\.)*")`)
	entry      = regexp.MustCompile(`\bput\(\s*("(?:[^"\\\n]|\\.)*"),\s*("(?:[^"\\\n]|\\.)*")\)`)
	comment    = regexp.MustCompile(`(?m)^\s*//.*$`)
	format     = regexp.MustCompile(`%[a-z]`)
	joined     = regexp.MustCompile(`"\s*\+\s*"`) // a long literal split over lines
	han        = regexp.MustCompile(`\p{Han}`)
)

// Chinese that is compared or looked up later, never shown as it stands.
var untranslated = map[string][]string{
	"Reader.java":       {`".*(edit|patch|write|修改).*"`},
	"MainActivity.java": {`"消息"`, `"项目"`, `"待办"`},
	// The owner's sender name and the everyone-mention keyword as the
	// desktop's protocol spells them; what is shown goes through tr().
	"Workspace.java": {`"我"`},
	"Rooms.java":     {`"所有人"`},
	"Controls.java": {
		`"模型"`, `"运行方式"`, `"上下文"`, `"查看改动并评论"`, `"新会话由谁来做"`,
		`"思考强度"`, `"压缩时机"`, `"终端画面"`, `"打开项目"`, `"新建项目"`,
	},
}

func TestEnglishComplete(t *testing.T) {
	raw, err := os.ReadFile("../src/Strings.java")
	if err != nil {
		t.Fatal(err)
	}
	english := map[string]string{}
	for _, m := range entry.FindAllStringSubmatch(joined.ReplaceAllString(string(raw), ""), -1) {
		if _, again := english[m[1]]; again {
			t.Errorf("%s is listed twice", m[1])
		}
		english[m[1]] = m[2]
		if m[2] == `""` || han.MatchString(m[2]) && m[1] != `"简体中文"` {
			t.Errorf("%s has no English: %s", m[1], m[2])
		}
		if !slices.Equal(format.FindAllString(m[1], -1), format.FindAllString(m[2], -1)) {
			t.Errorf("%s and %s take different arguments", m[1], m[2])
		}
	}
	files, _ := filepath.Glob("../src/*.java")
	if len(files) < 20 || len(english) < 300 {
		t.Fatalf("read %d files and %d entries", len(files), len(english))
	}
	for _, file := range files {
		name := filepath.Base(file)
		if name == "Strings.java" {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := joined.ReplaceAllString(comment.ReplaceAllString(string(raw), ""), "")
		for _, m := range translated.FindAllStringSubmatch(src, -1) {
			if han.MatchString(m[1]) && english[m[1]] == "" {
				t.Errorf("%s: %s has no English", name, m[1])
			}
		}
		for _, s := range javaString.FindAllString(translated.ReplaceAllString(src, ""), -1) {
			if !han.MatchString(s) {
				continue
			}
			if !slices.Contains(untranslated[name], s) {
				t.Errorf("%s: %s is not translated", name, s)
			} else if name != "Reader.java" && english[s] == "" {
				t.Errorf("%s: %s has no English", name, strings.Trim(s, `"`))
			}
		}
	}
}
