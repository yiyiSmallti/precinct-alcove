package diag

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func userinfoPart(t *rapid.T, label string) string {
	const raw = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~!$&'()*+,;="
	var b strings.Builder
	n := rapid.IntRange(6, 16).Draw(t, label+"Len")
	for i := 0; i < n; i++ {
		if rapid.IntRange(0, 9).Draw(t, label+"Pct") == 0 {
			b.WriteString("%" + rapid.SampledFrom([]string{"2F", "40", "3A", "23", "22", "5C"}).Draw(t, label+"Oct"))
			continue
		}
		b.WriteByte(raw[rapid.IntRange(0, len(raw)-1).Draw(t, label+"Ch")])
	}
	return b.String()
}

// TestProp_DiagRedactsProxyUserinfo: a proxy URL's user name and password
// never reach the diagnostics bundle, whatever url.Parse-accepted characters
// they hold and whether the URL is in a log line, an env dump or a JSON file
// (where & is written &). Covers a3bc946 (JSON escapes ended the match)
// and ee2742d (a ' ended the match).
func TestProp_DiagRedactsProxyUserinfo(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		user := userinfoPart(t, "user")
		pass := userinfoPart(t, "pass")
		raw := "http://" + user + ":" + pass + "@10.0.0.7:3128"
		if u, err := url.Parse(raw); err != nil || u.User == nil {
			t.Skip("not a URL url.Parse accepts")
		}
		var text string
		switch rapid.IntRange(0, 2).Draw(t, "form") {
		case 0:
			text = "2026-12-03 runtime env http_proxy=" + raw + " no_proxy=localhost\n"
		case 1:
			b, _ := json.Marshal(map[string]any{"proxy": map[string]string{"mode": "manual", "http": raw}})
			text = string(b)
		case 2:
			b, _ := json.MarshalIndent([]string{"HTTPS_PROXY=" + raw}, "", "  ")
			text = string(b)
		}
		got := string(newRedactor(nil, "").redact([]byte(text)))
		for _, secret := range []string{user, pass} {
			esc, _ := json.Marshal(secret)
			for _, form := range []string{secret, strings.Trim(string(esc), `"`)} {
				if strings.Contains(got, form) {
					t.Fatalf("%q survives in %q", form, got)
				}
			}
		}
	})
}
