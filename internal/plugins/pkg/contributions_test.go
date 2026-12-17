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
