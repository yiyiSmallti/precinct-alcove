package netproxy

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// userinfoChar draws one character url.Parse accepts raw in a userinfo
// (RFC 3986 unreserved and sub-delims), or a percent-encoded octet.
func userinfoPart(t *rapid.T, label string) string {
	const raw = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~!$&'()*+,;="
	var b strings.Builder
	n := rapid.IntRange(6, 16).Draw(t, label+"Len")
	for i := 0; i < n; i++ {
		if rapid.IntRange(0, 9).Draw(t, label+"Pct") == 0 {
			b.WriteString("%" + rapid.SampledFrom([]string{"2F", "40", "3A", "23", "3F", "20", "25", "E4"}).Draw(t, label+"Oct"))
			continue
		}
		b.WriteByte(raw[rapid.IntRange(0, len(raw)-1).Draw(t, label+"Ch")])
	}
	return b.String()
}

// TestProp_RedactProxyUserinfo: whatever characters a proxy user name or
// password holds (any that url.Parse accepts), and whether the URL appears
// raw in a log line or JSON-serialised (where & becomes &), Redact leaves
// neither of them in the text and keeps the host. Covers B-netproxy (ee2742d):
// a password with ' or & leaked through the old pattern.
func TestProp_RedactProxyUserinfo(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		user := userinfoPart(t, "user")
		pass := userinfoPart(t, "pass")
		scheme := rapid.SampledFrom([]string{"http", "https", "HTTP"}).Draw(t, "scheme")
		raw := scheme + "://" + user + ":" + pass + "@proxy.example:8080"
		u, err := url.Parse(raw)
		if err != nil || u.User == nil {
			t.Skip("not a URL url.Parse accepts")
		}
		var text string
		switch rapid.IntRange(0, 3).Draw(t, "form") {
		case 0:
			text = "proxy " + raw + " refused"
		case 1:
			text = "HTTPS_PROXY=" + raw + "\nPATH=/bin"
		case 2:
			b, _ := json.Marshal(map[string]string{"HTTP_PROXY": raw})
			text = string(b)
		case 3:
			b, _ := json.Marshal([]string{"HTTPS_PROXY=" + raw, "X=1"})
			text = "env: " + string(b)
		}
		got := Redact(text)
		for _, secret := range []string{user, pass} {
			if strings.Contains(got, secret) {
				t.Fatalf("secret %q survives in %q (from %q)", secret, got, text)
			}
			if esc, _ := json.Marshal(secret); strings.Contains(got, strings.Trim(string(esc), `"`)) {
				t.Fatalf("JSON-escaped secret %s survives in %q", esc, got)
			}
		}
		if !strings.Contains(got, "proxy.example:8080") {
			t.Fatalf("host lost: %q", got)
		}
	})
}
