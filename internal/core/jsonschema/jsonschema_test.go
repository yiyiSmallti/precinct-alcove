package jsonschema

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func openSchema(t *testing.T, files map[string]string) *Schema {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	addr, err := Address(filepath.Join(dir, "data.json"), "./schema.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Source{Root: dir, Cache: filepath.Join(dir, "cache")}.Open(addr)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func codes(s *Schema, text string) []Code {
	root, _ := Parse(text)
	var out []Code
	for _, p := range s.Check(root) {
		out = append(out, p.Code)
	}
	return out
}

func TestSchemaKeywords(t *testing.T) {
	for _, x := range []struct {
		schema, good, bad string
		code              Code
	}{
		{`{"type":"string"}`, `"a"`, `1`, WrongType},
		{`{"type":["integer","null"]}`, `3.0`, `3.5`, WrongType},
		{`{"enum":["a",1,{"b":2}]}`, `{"b":2.0}`, `"c"`, NotInEnum},
		{`{"const":null}`, `null`, `0`, NotConst},
		{`{"minimum":2}`, `2`, `1`, TooSmall},
		{`{"minimum":2,"exclusiveMinimum":true}`, `3`, `2`, TooSmall},
		{`{"exclusiveMaximum":2}`, `1`, `2`, TooLarge},
		{`{"multipleOf":0.1}`, `0.3`, `0.35`, NotMultiple},
		{`{"minLength":2}`, `"你好"`, `"你"`, TooShort},
		{`{"maxLength":1}`, `"你"`, `"ab"`, TooLong},
		{`{"pattern":"^a+$"}`, `"aa"`, `"ab"`, NotMatching},
		{`{"pattern":"^(?!x)"}`, `"x"`, ``, 0}, // an expression Go does not read
		{`{"minItems":1}`, `[1]`, `[]`, TooFewItems},
		{`{"maxItems":1}`, `[1]`, `[1,2]`, TooManyItems},
		{`{"uniqueItems":true}`, `[1,"1"]`, `[{"a":1,"b":2},{"b":2,"a":1}]`, NotUnique},
		{`{"items":{"type":"number"}}`, `[1]`, `[1,"a"]`, WrongType},
		{`{"items":[{"type":"number"}],"additionalItems":false}`, `[1]`, `[1,2]`, Forbidden},
		{`{"prefixItems":[{"type":"number"}],"items":{"type":"string"}}`, `[1,"a"]`, `[1,2]`, WrongType},
		{`{"contains":{"const":1}}`, `[2,1]`, `[2]`, NoItemMatches},
		{`{"required":["a"]}`, `{"a":1}`, `{}`, MissingName},
		{`{"properties":{"a":{"type":"number"}},"additionalProperties":false}`, `{"a":1,"$schema":"x"}`, `{"b":1}`, UnknownName},
		{`{"patternProperties":{"^x":{"type":"number"}},"additionalProperties":{"type":"string"}}`, `{"x1":1,"y":"a"}`, `{"y":1}`, WrongType},
		{`{"propertyNames":{"maxLength":1}}`, `{"a":1}`, `{"ab":1}`, BadName},
		{`{"minProperties":1}`, `{"a":1}`, `{}`, TooFewNames},
		{`{"maxProperties":1}`, `{"a":1}`, `{"a":1,"b":2}`, TooManyNames},
		{`{"dependencies":{"a":["b"]}}`, `{"a":1,"b":2}`, `{"a":1}`, MissingName},
		{`{"dependentSchemas":{"a":{"required":["b"]}}}`, `{"b":1}`, `{"a":1}`, MissingName},
		{`{"allOf":[{"type":"number"},{"minimum":2}]}`, `2`, `1`, TooSmall},
		{`{"anyOf":[{"type":"number"},{"type":"string"}]}`, `"a"`, `null`, WrongType},
		{`{"anyOf":[{"type":"object","properties":{"k":{"const":"a"},"v":{"type":"number"}}},{"type":"object","properties":{"k":{"const":"b"},"v":{"type":"string"}}}]}`, `{"k":"b","v":"x"}`, `{"k":"a","v":"x"}`, WrongType},
		{`{"oneOf":[{"type":"number"},{"minimum":2}]}`, `1`, `3`, MatchesMany},
		{`{"not":{"type":"number"}}`, `"a"`, `1`, Forbidden},
		{`{"if":{"required":["a"]},"then":{"required":["b"]},"else":{"required":["c"]}}`, `{"c":1}`, `{"a":1}`, MissingName},
		{`{"$ref":"#/definitions/a~1b","definitions":{"a/b":{"type":"number"}}}`, `1`, `"a"`, WrongType},
		{`{"$ref":"#n","$defs":{"x":{"$anchor":"n","type":"number"}}}`, `1`, `"a"`, WrongType},
		{`{"$id":"https://x.y/root.json","$ref":"part.json","$defs":{"x":{"$id":"part.json","$ref":"#/$defs/in","$defs":{"in":{"type":"number"}}}}}`, `1`, `"a"`, WrongType},
		{`{"$ref":"lib/other.json#/definitions/n"}`, `1`, `"a"`, WrongType},
		{`{"$ref":"#"}`, `1`, ``, 0}, // itself, without end
		{`{"properties":{"a":{"deprecated":true}}}`, `{"b":1}`, `{"a":1}`, Deprecated},
		{`false`, ``, `1`, Forbidden},
	} {
		s := openSchema(t, map[string]string{"schema.json": x.schema, "lib/other.json": `{"definitions":{"n":{"$ref":"more.json"}}}`, "lib/more.json": `{"type":"number"}`})
		if x.good != "" {
			if got := codes(s, x.good); len(got) != 0 {
				t.Errorf("%s: %s is wrong: %v", x.schema, x.good, got)
			}
		}
		if x.bad != "" {
			if got := codes(s, x.bad); !slices.Equal(got, []Code{x.code}) {
				t.Errorf("%s: %s gives %v, want %v", x.schema, x.bad, got, x.code)
			}
		}
	}
}

func TestParseForgives(t *testing.T) {
	root, ok := Parse("\ufeff{ // note\n \"a\": [1, 2,], /* b */ \"c\": {\"d\": \"e\\n\"},\n}")
	if !ok || len(root.Get("a").Items) != 2 || root.Get("c").Get("d").Str != "e\n" {
		t.Fatalf("%v %+v", ok, root)
	}
	for _, text := range []string{"", "{", `{"a"`, `{"a":`, `{"a": tru, "b": 1}`, `{"a: 1` + "\n" + `"b": 1}`, "[1 2", "[}", "{]", strings.Repeat("[", 5000), "{\"a\":1}x", "\xff", `{"a":@}`, `[/]`} {
		if _, ok := Parse(text); ok {
			t.Errorf("%q is well", text)
		}
	}
	if root, _ := Parse(`{"a": tru, "b": 1}`); root.Get("b").Num != 1 {
		t.Error("stopped at the mistake")
	}
}

const petSchema = `{
  "type": "object",
  "properties": {
    "$schema": {"type": "string"},
    "name": {"type": "string", "description": "宠物的名字"},
    "kind": {"enum": ["cat", "dog"]},
    "tame": {"type": "boolean"},
    "owner": {"$ref": "#/$defs/person"},
    "toys": {"type": "array", "items": {"$ref": "#/$defs/toy"}}
  },
  "$defs": {
    "person": {"description": "谁养的", "properties": {"email": {"type": "string"}, "say \"hi\"": {}}},
    "toy": {"oneOf": [{"properties": {"ball": {"type": "number"}}}, {"properties": {"bone": {}}}]}
  }
}`

func TestSchemaCompletes(t *testing.T) {
	s := openSchema(t, map[string]string{"schema.json": petSchema})
	for text, want := range map[string]string{ // | is the caret
		`{|}`:                            `$schema: kind: name: owner: tame: toys:`,
		`{"name": "a", |}`:               `$schema: kind: owner: tame: toys:`,
		`{"na|"}`:                        `$schema kind name owner tame toys`,
		`{"na|": 1}`:                     `$schema kind name owner tame toys`,
		`{"kind": |}`:                    `"cat" "dog"`,
		`{"kind": "|"}`:                  `cat dog`,
		`{"kind": "|`:                    `cat" dog"`,
		`{"tame": t|`:                    `false true`,
		`{"owner": {"|`:                  `email": say \"hi\"":`,
		`{"toys": [{"ball": 1}, {"|"}]}`: `ball bone`,
		`{"name": "a" |}`:                ``,
		`{"name"|}`:                      ``,
		`{ // a |` + "\n}":               ``,
		`{"kind": "cat"} |`:              ``,
	} {
		at := strings.Index(text, "|")
		_, got := s.Complete(strings.Replace(text, "|", "", 1), at)
		var out []string
		for _, x := range got {
			out = append(out, strings.TrimSpace(x.Insert))
		}
		slices.Sort(out)
		// Names outside a string come with their quotes; leave them out here.
		joined := strings.Join(out, " ")
		if strings.Contains(want, ":") && !strings.Contains(text, `{"|`) {
			joined = strings.ReplaceAll(joined, `"`, "")
		}
		if joined != want {
			t.Errorf("%s: %s, want %s", text, joined, want)
		}
	}
	text := `{"name": "a", "owner": {"email": "x"}}`
	root, _ := Parse(text)
	if a, b, title, kind, doc := s.Hover(root, 3); text[a:b] != `"name"` || title != "name" || kind != "string" || doc != "宠物的名字" {
		t.Error(a, b, title, kind, doc)
	}
	if _, _, title, _, doc := s.Hover(root, strings.Index(text, "owner")); title != "owner" || doc != "谁养的" {
		t.Error(title, doc)
	}
	if a, b, _, _, _ := s.Hover(root, 0); a != b {
		t.Error("something on the brace")
	}
}

func TestSchemaStaysInWorkspace(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "out.json")
	if err := os.WriteFile(out, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	src := Source{Root: dir}
	for _, ref := range []string{out, "../out.json"} {
		addr, err := Address(filepath.Join(dir, "a.json"), ref)
		if err == nil {
			_, err = src.Open(addr)
		}
		if err == nil {
			t.Errorf("%s was read", ref)
		}
	}
	if err := os.Symlink(out, filepath.Join(dir, "link.json")); err == nil {
		addr, _ := Address(filepath.Join(dir, "a.json"), "link.json")
		if _, err := src.Open(addr); err == nil {
			t.Error("a link out was followed")
		}
	}
	if _, err := join("https://x.y/a.json", "file:///etc/passwd"); err == nil {
		t.Error("a schema of the web names a file")
	}
}

func TestSchemaDownload(t *testing.T) {
	dir := t.TempDir()
	var asked []string
	src := Source{Root: dir, Cache: filepath.Join(dir, "cache"), Fetch: func(_ context.Context, u string) ([]byte, error) {
		asked = append(asked, u)
		switch u {
		case "https://x.y/s.json":
			return []byte(`{"properties":{"a":{"$ref":"t.json#/definitions/n"},"b":{"$ref":"gone.json"}}}`), nil
		case "https://x.y/t.json":
			return []byte(`{"definitions":{"n":{"type":"number"}}}`), nil
		}
		return nil, errors.New("404")
	}}
	addr, _ := Address(filepath.Join(dir, "a.json"), "http://x.y/s.json#")
	_, err := src.Open(addr)
	if r, ok := errors.AsType[*Remote](err); !ok || r.Host() != "x.y" || len(asked) != 0 {
		t.Fatalf("%v, asked %v", err, asked)
	}
	if err := src.Download(context.Background(), addr); err != nil {
		t.Fatal(err)
	}
	s, err := src.Open(addr)
	if err != nil {
		t.Fatal(err)
	}
	if got := codes(s, `{"a":"x","b":1}`); !slices.Equal(got, []Code{WrongType}) {
		t.Error(got)
	}
	if !slices.Equal(s.Missing(), []string{"https://x.y/gone.json"}) || len(asked) != 3 {
		t.Error(s.Missing(), asked)
	}
	if s.Changed() {
		t.Error("changed on its own")
	}
	if err := os.Chtimes(src.kept("https://x.y/s.json"), time.Now(), time.Now().Add(time.Hour)); err != nil || !s.Changed() {
		t.Error("the change was not seen")
	}
}

func FuzzSchema(f *testing.F) {
	f.Add(petSchema, `{"name": 1, "kind": "x"}`, 5)
	f.Fuzz(func(t *testing.T, schema, text string, at int) {
		d, err := parseDoc("https://x.y/s.json", schema)
		if err != nil {
			return
		}
		s := &Schema{docs: map[string]*doc{d.addr: d}, root: d.ids[d.addr], re: patterns{}}
		root, _ := Parse(text)
		s.Check(root)
		at = max(0, min(at, len(text)))
		s.Hover(root, at)
		if start, _ := s.Complete(text, at); start < 0 || start > at {
			t.Fatalf("%q at %d starts at %d", text, at, start)
		}
	})
}
