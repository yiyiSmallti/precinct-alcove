package browser

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// loginHost is a host explicit enough to tell a login from prose with an @.
var loginHost = regexp.MustCompile(`(?i)^(?:(?:[a-z0-9_-]+\.)+[a-z0-9-]*[a-z][a-z0-9-]*\.?|(?:\d{1,3}\.){3}\d{1,3}|localhost|\[[0-9a-f:.]+\]|[a-z0-9._-]+:\d+)(?::\d+)?$`)

// loginAddress is the https address of a login typed without its scheme
// ("user:password@host/path"), "" when text is not a well-formed one.
func loginAddress(text string) string {
	if strings.ContainsFunc(text, unicode.IsSpace) {
		return ""
	}
	u, err := url.Parse("https://" + strings.TrimPrefix(text, "//"))
	if err != nil || u.Hostname() == "" || u.User.Username() == "" {
		return ""
	}
	// A name alone (react@18, user@server) is a search unless the host is
	// plainly one.
	if pass, ok := u.User.Password(); ok && searchOperator(u.User.Username(), pass) || !ok && !loginHost.MatchString(u.Host) {
		return ""
	}
	return u.String()
}

// mayHoldLogin reports whether text that does not parse as an address could
// still be a login: a typo in one, or a password with spaces or slashes.
// Such text must not reach a search provider.
func mayHoldLogin(text string) bool {
	raw := strings.TrimPrefix(text, "//")
	explicit := raw != text
	if scheme, rest, ok := strings.Cut(raw, "://"); ok && !strings.ContainsFunc(scheme, unicode.IsSpace) && !strings.ContainsAny(scheme, "@:/?#") {
		raw, explicit = rest, true
	}
	at := strings.LastIndexByte(raw, '@')
	if at < 0 {
		return false
	}
	if explicit {
		return true
	}
	name, pass, ok := strings.Cut(raw[:at], ":")
	if !ok || name == "" || pass == "" || strings.ContainsFunc(name, unicode.IsSpace) || searchOperator(name, pass) {
		return false
	}
	// Prose puts a space after its colon ("Note: mail a@b.com").
	if unicode.IsSpace([]rune(pass)[0]) {
		return false
	}
	if !strings.ContainsFunc(pass, unicode.IsSpace) {
		return true
	}
	host := raw[at+1:]
	if i := strings.IndexAny(host, "/?# "); i >= 0 {
		host = host[:i]
	}
	return loginHost.MatchString(host)
}

// searchOperator tells "site:x.com/@name" from a login. An operand with a
// colon of its own may hold one, as in "site:https://user:password@host".
func searchOperator(name, operand string) bool {
	return slices.Contains([]string{"site", "cache", "link", "related", "inurl", "intitle", "from", "to"}, strings.ToLower(name)) &&
		!strings.Contains(operand, ":")
}

// Generic names (key, code) count only as a URL parameter, so that console
// lines such as "exit code=1" stay readable.
var signedText = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sig|signature|credential|x-(?:amz|goog)-(?:signature|credential|security-token)|awsaccesskeyid|googleaccessid)=|(?:^|[?&;#])(?:auth|key|code|jwt|hmac)=|://[^/?#\s]*@|[^:/?#\s]+:[^/?#@\s]+@`)

func secretText(text string) bool {
	for range 3 {
		if sensitive.MatchString(text) || signedText.MatchString(text) {
			return true
		}
		decoded, err := url.QueryUnescape(text)
		if err != nil || decoded == text {
			break
		}
		text = decoded
	}
	return false
}

func savedTitle(title string) string {
	// Some sites use the entire URL as the page title.
	if secretText(title) {
		return "[已隐藏]"
	}
	return Public(title, 256)
}

func safeQuery(raw string) string {
	q, _ := url.ParseQuery(raw)
	for k, values := range q {
		if secretText(k+"=") || slices.ContainsFunc(values, secretText) {
			q.Del(k)
		}
	}
	return q.Encode()
}

// SafeURL keeps ordinary query parameters and hash-router paths in the
// library. Never copy userinfo, queries or fragments into design prompts.
func SafeURL(raw string, keepQuery bool) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || len(raw) > 8192 {
		return ""
	}
	u.User = nil
	u.ForceQuery = false
	fragment := u.EscapedFragment()
	u.Fragment, u.RawFragment = "", ""
	if !keepQuery {
		u.RawQuery = ""
		return u.String()
	}
	u.RawQuery = safeQuery(u.RawQuery)
	if strings.HasPrefix(fragment, "/") || strings.HasPrefix(fragment, "!/") {
		path, query, _ := strings.Cut(fragment, "?")
		if !secretText(path) && !strings.HasPrefix(strings.TrimPrefix(path, "!"), "//") {
			if q := safeQuery(query); q != "" {
				path += "?" + q
			}
			return u.String() + "#" + path
		}
	}
	return u.String()
}

func cleanEntries(entries []Entry) []Entry {
	out := slices.Clone(entries)
	for i := range out {
		out[i].URL = SafeURL(out[i].URL, true)
		out[i].Title = savedTitle(out[i].Title)
	}
	return slices.DeleteFunc(out, func(e Entry) bool { return e.URL == "" })
}

// Older releases could store signed links. Sanitize on read and before
// copying the previous file to .bak, retaining unrelated settings verbatim.
func cleanLibrary(data []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	changed := false
	for key, raw := range fields {
		if !strings.EqualFold(key, "History") && !strings.EqualFold(key, "Favorites") {
			continue
		}
		var entries []Entry
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		clean := cleanEntries(entries)
		if !slices.Equal(entries, clean) {
			b, err := json.Marshal(clean)
			if err != nil {
				return nil, err
			}
			fields[key], changed = b, true
		}
	}
	if !changed {
		return data, nil
	}
	return json.Marshal(fields)
}
