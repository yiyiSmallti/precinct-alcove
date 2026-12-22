package pkg

import (
	"encoding/json"
	"testing"
)

func TestExtensionValidation(t *testing.T) {
	for _, data := range []string{
		`{"themes":[{"id":"pink","title":"粉","accent":"red"}]}`,
		`{"keybindings":[{"key":"Mod+Shift+L","command":"x"}]}`,
		`{"panels":[{"id":"p","title":"x","items":[{"text":"do","command":"missing"}]}]}`,
		`{"commands":[{"id":"foo","title":"x","action":"tasks.open"},{"id":"FOO","title":"y","action":"plugins.open"}]}`,
		`{"commands":[{"id":"cmd","title":"x","action":"tasks.open"}],"hooks":[{"event":"editor.open","command":"cmd"}]}`,
		`{"languagePacks":[{"locale":"en","displayName":"English","strings":{"approve":"Deny"}}]}`,
		`{"fonts":[{"family":"Unsafe","path":"../unsafe.ttf"}]}`,
		`{"customEditors":[{"id":"e","title":"x","preview":"lines","filenames":["CON"]}]}`,
	} {
		var c Contributions
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			t.Fatal(err)
		}
		if err := c.Check(false, nil); err == nil {
			t.Fatal(data)
		}
	}
	simple := FileMatch{Extensions: []string{".json"}}
	compound := FileMatch{Extensions: []string{".draw.json"}}
	exact := FileMatch{Filenames: []string{"test.draw.json"}}
	file := "TEST.DRAW.JSON"
	if !(exact.Score(file) > compound.Score(file) && compound.Score(file) > simple.Score(file) && simple.Score(file) > 0) {
		t.Fatal("file precedence")
	}
}

func TestExtensionHookDeclarations(t *testing.T) {
	check := func(raw string, sidecar bool) error {
		t.Helper()
		var c Contributions
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatal(err)
		}
		return c.Check(sidecar, map[string]bool{"editor/index.html": true, "editor/main.js": true})
	}
	cmd := `"commands":[{"id":"cmd","title":"x","action":"message","text":"t"}],`
	for raw, sidecar := range map[string]bool{
		`{"hooks":[{"event":"editor.save.before"}]}`:                                                                   false, // nobody to ask
		`{"hooks":[{"event":"workspace.changed"}]}`:                                                                    true,
		`{"hooks":[{"event":"agent.tool.after","onError":"deny"}]}`:                                                    true, // decides nothing
		`{"hooks":[{"event":"agent.tool.before","onError":"maybe"}]}`:                                                  true,
		`{` + cmd + `"hooks":[{"event":"editor.save.before","command":"cmd"}]}`:                                        true, // a command cannot decide
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"entry":"missing.html"}]}`:                        true,
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"entry":"editor/main.js"}]}`:                      true,
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"entry":"../editor/index.html"}]}`:                true,
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"entry":"editor/index.html","preview":"lines"}]}`: true,
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"preview":"lines","contentKind":"bytes"}]}`:       true,
	} {
		if check(raw, sidecar) == nil {
			t.Error("accepted", raw)
		}
	}
	for _, raw := range []string{
		`{"hooks":[{"event":"editor.save.before","onError":"deny"},{"event":"agent.tool.after"}]}`,
		`{"customEditors":[{"id":"e","title":"x","extensions":[".d"],"entry":"editor/index.html","contentKind":"bytes"}]}`,
	} {
		if err := check(raw, true); err != nil {
			t.Error(raw, err)
		}
	}
}

func TestExtensionContentNeedsProfiles(t *testing.T) {
	p := &Package{Name: "guard", Version: "1.0.0", Alcove: &Alcove{Protocol: Protocol, Host: "*",
		Sidecar: map[string]string{NodeCommand: "side.js"}, Contributes: &Contributions{Hooks: []Hook{{Event: "editor.save.before"}}}}}
	found := func() bool {
		for _, i := range p.Check(Env{AlcoveVersion: "1.0.0"}) {
			if i.Code == "profiles" {
				return true
			}
		}
		return false
	}
	if !found() {
		t.Error("a plugin given saved text need not say for which workspaces")
	}
	p.Alcove.Profiles = []string{"personal"}
	if found() {
		t.Error("refused with profiles")
	}
}

func TestExtensionReviewKey(t *testing.T) {
	var none *Contributions
	panel := func(id, title, text string) *Contributions {
		return &Contributions{Panels: []Panel{{Named: Named{ID: id, Title: title}, Items: []PanelItem{{Text: text}}}}}
	}
	if none.ReviewKey() != (&Contributions{Hooks: []Hook{}}).ReviewKey() {
		t.Error("nothing differs from nothing")
	}
	base := panel("home", "首页", "一").ReviewKey()
	if base == none.ReviewKey() {
		t.Error("a first panel is not reviewed")
	}
	if base != panel("home", "主页", "二").ReviewKey() {
		t.Error("new wording is reviewed")
	}
	if base == panel("other", "首页", "一").ReviewKey() {
		t.Error("another panel is not reviewed")
	}
	editor := func(entry string, ext ...string) string {
		return (&Contributions{Editors: []CustomEditor{{Named: Named{ID: "e"}, Entry: entry, FileMatch: FileMatch{Extensions: ext}}}}).ReviewKey()
	}
	if editor("a.html", ".a", ".b") != editor("a.html", ".b", ".a") || editor("a.html", ".a") == editor("a.html", ".a", ".b") || editor("", ".a") == editor("a.html", ".a") {
		t.Error("what an editor opens is not what is reviewed")
	}
}

func TestWebPageDeclarations(t *testing.T) {
	files := map[string]bool{"web/index.html": true, "web/main.js": true}
	check := func(raw string) error {
		t.Helper()
		var c Contributions
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatal(err)
		}
		return c.Check(false, files)
	}
	const page = `{"id":"home","title":"首页","entry":"web/index.html"}`
	if err := check(`{"pages":[` + page + `],"commands":[{"id":"open","title":"打开","action":"page.open","target":"home"}]}`); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"pages":[{"id":"home","title":"首页","entry":"web/main.js"}]}`,
		`{"pages":[{"id":"home","title":"首页","entry":"web/missing.html"}]}`,
		`{"pages":[{"id":"home","title":"首页","entry":"../index.html"}]}`,
		`{"pages":[{"id":"home","title":"首页","entry":"https://example.com/index.html"}]}`,
		`{"pages":[{"id":"home","title":"","entry":"web/index.html"}]}`,
		`{"pages":[{"id":"home","title":"首页","entry":"web/index.html","icon":"skull"}]}`,
		`{"pages":[` + page + `,` + page + `]}`,
		`{"pages":[` + page + `],"commands":[{"id":"open","title":"打开","action":"page.open","target":"other"}]}`,
	} {
		if check(raw) == nil {
			t.Error("accepted", raw)
		}
	}
	key := func(entry string) string {
		return (&Contributions{Pages: []WebPage{{Named: Named{ID: "home"}, Entry: entry}}}).ReviewKey()
	}
	var none *Contributions
	if key("a.html") == none.ReviewKey() || key("a.html") == key("b.html") {
		t.Error("a new page is not reviewed")
	}
}
