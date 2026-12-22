package skillshare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func sample1() []Skill {
	return []Skill{
		{Name: "b-two", Files: []File{{Path: "SKILL.md", Data: []byte("# two <&>\u2028\r\n")}}},
		{Name: "a-one", Description: "说明", Files: []File{
			{Path: "run.sh", Data: []byte("#!/bin/sh\n"), Exec: true},
			{Path: "SKILL.md", Data: []byte("---\nname: a-one\n---\n")},
			{Path: "img/logo.bin", Data: []byte{0, 1, 0xff, 0xfe}},
		}},
	}
}

func TestPackageRoundTrip(t *testing.T) {
	doc, digest, err := Encode("两个", time.Unix(1, 0), sample1())
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "两个" || p.Digest != digest || len(p.Skills) != 2 || p.Skills[0].Name != "a-one" {
		t.Fatalf("%+v", p)
	}
	one := p.Skills[0].Files
	if len(one) != 3 || one[1].Path != "img/logo.bin" || string(one[1].Data) != "\x00\x01\xff\xfe" || !one[2].Exec || !one[2].Script() {
		t.Fatalf("%+v", one)
	}
	if string(p.Skills[1].Files[0].Data) != "# two <&>\u2028\r\n" {
		t.Fatalf("%q", p.Skills[1].Files[0].Data)
	}
}

func TestDecodeRefuses(t *testing.T) {
	good, _, err := Encode("x", time.Time{}, sample1())
	if err != nil {
		t.Fatal(err)
	}
	edit := func(f func(*document)) []byte {
		var d document
		if err := json.Unmarshal(good, &d); err != nil {
			t.Fatal(err)
		}
		f(&d)
		b, _ := json.Marshal(d)
		return b
	}
	for name, b := range map[string][]byte{
		"html":        []byte("<html>"),
		"other json":  []byte(`{"a":1}`),
		"newer":       edit(func(d *document) { d.Version = 2 }),
		"no skills":   edit(func(d *document) { d.Skills = nil }),
		"content":     edit(func(d *document) { d.Skills[0].Files[0].Content += "x" }),
		"size":        edit(func(d *document) { d.Skills[0].Files[0].Size++ }),
		"encoding":    edit(func(d *document) { d.Skills[0].Files[0].Encoding = "gzip" }),
		"mode":        edit(func(d *document) { d.Skills[0].Files[0].Exec = true }),
		"digest":      edit(func(d *document) { d.Digest = "" }),
		"name":        edit(func(d *document) { d.Skills[0].Name = "../x" }),
		"no SKILL.md": edit(func(d *document) { d.Skills[1].Files[0].Path = "README.md" }),
		"two alike":   edit(func(d *document) { d.Skills[1].Name = d.Skills[0].Name }),
	} {
		if _, err := Decode(b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPaths(t *testing.T) {
	for _, p := range []string{"", "/etc/x", "../x", "a/../x", "a//b", "./a", `a\b`, "C:/x", "a:b", ".env", "a/.git/config", "con", "a/NUL.txt", "a ", "a.", "a\x00b", "a\nb", "x\u202egnp.sh", strings.Repeat("a/", 20) + "b"} {
		if checkPath(p) == nil {
			t.Errorf("%q was accepted", p)
		}
	}
	for _, p := range []string{"SKILL.md", "a/b-c/d.txt", "说明/表.md", "console.md"} {
		if err := checkPath(p); err != nil {
			t.Error(err)
		}
	}
	doc := File{Path: "SKILL.md"}
	for _, two := range [][2]string{{"a.txt", "A.txt"}, {"a", "a/b"}, {"a/b", "A"}} {
		if check([]Skill{{Name: "x", Files: []File{doc, {Path: two[0]}, {Path: two[1]}}}}) == nil {
			t.Errorf("%v were accepted", two)
		}
	}
	if check([]Skill{{Name: "x", Files: []File{doc, {Path: "big", Data: make([]byte, MaxContent+1)}}}}) == nil {
		t.Error("too much content was accepted")
	}
}

func TestScan(t *testing.T) {
	sk := Skill{Name: "s", Files: []File{
		{Path: "SKILL.md", Data: []byte("用 api_key: YOUR_API_KEY 或 token=$TOKEN\npassword: your-password-1\nsee https://example.com/a:b@c\n")},
		{Path: "a.sh", Data: []byte("x\nKEY=ghp_" + strings.Repeat("a1", 15) + "\n")},
		{Path: "b.py", Data: []byte("password = \"hunter2hunter2\"\ngit clone https://me:pw123@git.example.com/x\n")},
		{Path: "c.txt", Data: []byte("-----BEGIN RSA PRIVATE KEY-----\nvault-value\n")},
		{Path: "server.pem", Data: []byte("x")},
	}}
	got := Scan(sk, func(s string) string { return strings.ReplaceAll(s, "vault-value", "***") })
	want := []Finding{{"s/a.sh", 2, whyKey}, {"s/b.py", 1, whyAssigned}, {"s/b.py", 2, whyURL}, {"s/c.txt", 1, whyPrivate}, {"s/c.txt", 2, whyProject}, {"s/server.pem", 0, whyFile}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, want %+v", got[i], want[i])
		}
	}
}

func TestCheckLink(t *testing.T) {
	for _, l := range []string{"", "x", "http://example.com/a", "file:///etc/passwd", "https://u:p@example.com/", "https://localhost/a", "https://a.localhost/", "https://nas/", "https://nas.local/", "https://127.0.0.1/", "https://127.1/", "https://2130706433/", "https://0x7f.0.0.1/", "https://10.0.0.1/", "https://192.168.1.2:9000/", "https://169.254.169.254/latest", "https://100.64.0.1/", "https://198.18.0.1/", "https://[::1]/", "https://[fd00::1]/", "https://[fe80::1]/", "https://[::ffff:127.0.0.1]/", "https://[64:ff9b::7f00:1]/", "https://0.0.0.0/"} {
		if _, err := CheckLink(l); err == nil {
			t.Errorf("%s was accepted", l)
		}
	}
	for _, l := range []string{"https://gist.github.com/me/0123456789abcdef0123", " https://s3.example.com:9000/b/x.json#a ", "https://8.8.8.8/x", "https://[2606:4700::1111]/"} {
		if _, err := CheckLink(l); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
	if !dialable(netip.MustParseAddr("198.18.3.4")) || dialable(netip.MustParseAddr("127.0.0.1")) || dialable(netip.MustParseAddr("::ffff:10.0.0.1")) {
		t.Error("dialable")
	}
}

// The address dialled is what counts, not the name: a server on this
// computer is not reached whatever it is called.
func TestGuardRefusesLocalAddress(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	if c, err := newGuard(nil).direct.DialContext(context.Background(), "tcp", u.Host); !errors.Is(err, errInternal) {
		if c != nil {
			c.Close()
		}
		t.Fatal(err)
	}
	if _, err := (Fetcher{}).Fetch(context.Background(), srv.URL); !errors.Is(err, errInternal) || hit {
		t.Fatal(err, hit)
	}
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(r *http.Request, code int, body string, location string) *http.Response {
	h := http.Header{}
	if location != "" {
		h.Set("Location", location)
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestFetch(t *testing.T) {
	doc, _, err := Encode("x", time.Time{}, sample1())
	if err != nil {
		t.Fatal(err)
	}
	const id = "0123456789abcdef0123456789abcdef"
	gist := func(content string, truncated bool) string {
		b, _ := json.Marshal(map[string]any{"files": map[string]any{FileName: map[string]any{"content": content, "truncated": truncated, "raw_url": "https://gist.githubusercontent.com/raw"}}})
		return string(b)
	}
	limited, truncated := false, false
	f := Fetcher{RoundTripper: trip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.URL.Scheme != "https" {
			t.Errorf("%s %v", r.URL, r.Header)
		}
		switch r.URL.String() {
		case "https://api.github.com/gists/" + id:
			switch {
			case limited:
				return answer(r, 403, "", ""), nil
			case truncated:
				return answer(r, 200, gist("{", true), ""), nil
			}
			return answer(r, 200, gist(string(doc), false), ""), nil
		case "https://gist.githubusercontent.com/raw", "https://cdn.example.com/b.json":
			return answer(r, 200, string(doc), ""), nil
		case "https://gist.github.com/" + id + "/raw/" + FileName:
			return answer(r, 302, "", "https://gist.githubusercontent.com/raw"), nil
		case "https://cdn.example.com/inside":
			return answer(r, 302, "", "https://192.168.0.1/b.json"), nil
		case "https://cdn.example.com/s/index.html":
			return answer(r, 200, `<html><link rel="alternate" type="`+MediaType+`" href="b.json"></html>`, ""), nil
		case "https://cdn.example.com/s/b.json":
			return answer(r, 200, string(doc), ""), nil
		case "https://cdn.example.com/away.html":
			return answer(r, 200, `<link rel="alternate" type="`+MediaType+`" href="https://other.example.com/b.json">`, ""), nil
		case "https://cdn.example.com/plain":
			return answer(r, 302, "", "http://cdn.example.com/b.json"), nil
		}
		return answer(r, 404, "", ""), nil
	})}
	get := func(link string) error {
		p, err := f.Fetch(context.Background(), link)
		if err == nil && len(p.Skills) != 2 {
			t.Errorf("%s: %+v", link, p)
		}
		return err
	}
	for _, l := range []string{"https://cdn.example.com/b.json", "https://gist.github.com/me/" + id, "https://gist.github.com/" + id} {
		if err := get(l); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
	// A share's page leads to the document next to it, and nowhere else.
	if err := get("https://cdn.example.com/s/index.html"); err != nil {
		t.Error("page", err)
	}
	if err := get(DeepLink("https://cdn.example.com/s/index.html")); err == nil {
		t.Error("fetched an alcove:// link")
	}
	if err := get("https://cdn.example.com/away.html"); !errors.Is(err, errNotShare) {
		t.Error("followed a page to another host", err)
	}
	truncated = true
	if err := get("https://gist.github.com/me/" + id); err != nil {
		t.Error("truncated", err)
	}
	limited = true
	if err := get("https://gist.github.com/me/" + id); err != nil {
		t.Error("limited", err)
	}
	if err := get("https://cdn.example.com/inside"); !errors.Is(err, errInternal) {
		t.Error(err)
	}
	if err := get("https://cdn.example.com/plain"); err == nil {
		t.Error("followed a redirect to http")
	}
	if err := get("https://cdn.example.com/gone"); err == nil || !strings.Contains(err.Error(), "撤回") {
		t.Error(err)
	}
}

func TestDeepLink(t *testing.T) {
	link := "https://gist.github.com/me/0123456789abcdef0123456789abcdef?a=1&b=2"
	d := DeepLink(link)
	if !strings.HasPrefix(d, "alcove://skills/open?link=https%3A%2F%2F") {
		t.Fatal(d)
	}
	if got, ok := FromDeepLink(d); !ok || got != link {
		t.Fatal(got, ok)
	}
	for _, bad := range []string{link, "alcove://plugin/x/open?link=https://a.example.com", "alcove://skills/open", "alcove://skills/other?link=https://a.example.com"} {
		if got, ok := FromDeepLink(bad); ok {
			t.Error(bad, got)
		}
	}
}

func TestScanBlocks(t *testing.T) {
	sk := Skill{Name: "s", Files: []File{{Path: "SKILL.md", Data: []byte(
		"export OPENAI_API_KEY=sk-your-key-here-0123456789\nAKIA0123456789ABCDEF\npassword: hunter2hunter2\n")}}}
	got := Scan(sk, nil)
	if len(got) != 3 || got[0].Why != whySample || got[1].Why != whyKey || got[2].Why != whyAssigned {
		t.Fatalf("%+v", got)
	}
	if got[0].Blocking() || !got[1].Blocking() || got[2].Blocking() {
		t.Fatalf("%+v", got)
	}
}
