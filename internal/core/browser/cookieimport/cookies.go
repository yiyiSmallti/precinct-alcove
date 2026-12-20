// Package cookieimport reads the cookies of a file or of a browser installed
// on this computer, for the user to bring their sign-ins along. It reads
// nothing until asked, and writes nothing but a temporary copy of a browser's
// database, which it deletes.
package cookieimport

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Cookie is one to import. Domain starts with a dot when subdomains get it
// too.
type Cookie struct {
	Name, Value, Domain, Path string
	Expires                   time.Time // zero: until the browser quits
	Secure, HTTPOnly          bool
	SameSite                  string // lax, strict, none, or "" when not said
}

// Result is what was read. Skipped are those that would not work elsewhere or
// are over; Locked those the browser keeps to itself.
type Result struct {
	Cookies []Cookie
	Skipped int
	Locked  int
}

// A Site is a domain with how many cookies it has.
type Site struct {
	Domain string
	Count  int
}

var (
	// ErrFormat: the file is none of those known.
	ErrFormat = errors.New("无法识别这个文件，请选择 JSON 或 cookies.txt")
	// ErrBusy: the browser holds its cookies while it runs.
	ErrBusy = errors.New("请先完全退出这个浏览器，再试一次")
	// ErrDenied: the user, or the system, said no.
	ErrDenied = errors.New("没有得到读取授权")
	// ErrDiskAccess: macOS keeps Safari's files from other applications.
	ErrDiskAccess = errors.New("请在系统设置的“隐私与安全性 > 完全磁盘访问权限”里允许 Alcove，再试一次")
	// ErrLocked: every cookie is one only the browser itself can read.
	ErrLocked = errors.New("这个浏览器不让其他应用读取登录。请在它里面导出成文件，再从文件导入")
	// ErrNone: there is nothing to read.
	ErrNone = errors.New("没有找到 Cookie")
)

const maxFile = 20 << 20

// Wanted says whether a cookie of domain is for one of sites, which is empty
// for all of them.
func Wanted(domain string, sites []string) bool {
	domain = strings.TrimPrefix(strings.ToLower(domain), ".")
	return len(sites) == 0 || slices.ContainsFunc(sites, func(site string) bool {
		return domain == site || strings.HasSuffix(domain, "."+site)
	})
}

// SiteList reads the sites someone typed, apart by commas or spaces.
func SiteList(text string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(",，、; \t\r\n", r) }) {
		f = strings.ToLower(f)
		if _, rest, ok := strings.Cut(f, "://"); ok {
			f = rest
		}
		f, _, _ = strings.Cut(f, "/")
		f, _, _ = strings.Cut(f, ":")
		if f = strings.TrimPrefix(strings.TrimPrefix(f, "*"), "."); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// Sites are the domains of cookies, those with the most first.
func Sites(cookies []Cookie) []Site {
	count := map[string]int{}
	for _, c := range cookies {
		count[strings.TrimPrefix(c.Domain, ".")]++
	}
	return sortSites(count)
}

func sortSites(count map[string]int) []Site {
	out := make([]Site, 0, len(count))
	for d, n := range count {
		out = append(out, Site{d, n})
	}
	slices.SortFunc(out, func(a, b Site) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Domain, b.Domain)
	})
	return out
}

// tied are Google's cookies that are tied to the browser they came from: in
// another they end the session they belong to.
var tied = []string{"SIDCC", "__Secure-1PSIDCC", "__Secure-3PSIDCC", "__Secure-STRP", "AEC"}

// add keeps c if it can work elsewhere.
func (r *Result) add(c Cookie, now time.Time) {
	c.Domain = strings.ToLower(strings.TrimSpace(c.Domain))
	if c.Path == "" {
		c.Path = "/"
	}
	host := strings.TrimPrefix(c.Domain, ".")
	google := host == "google.com" || strings.HasSuffix(host, ".google.com")
	if host == "" || strings.ContainsAny(host, "/ :@") || c.Name == "" || !c.Expires.IsZero() && !c.Expires.After(now) || google && slices.Contains(tied, c.Name) {
		r.Skipped++
		return
	}
	if c.SameSite == "none" && !c.Secure {
		c.SameSite = "" // only secure ones may be: the site did not say
	}
	r.Cookies = append(r.Cookies, c)
}

// File reads a cookie file: JSON as browser extensions and test tools export
// it, or the cookies.txt of old.
func File(path string, now time.Time) (Result, error) {
	f, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return Result{}, err
	}
	if len(data) > maxFile {
		return Result{}, ErrFormat
	}
	return Parse(data, now)
}

// Parse reads the content of a cookie file.
func Parse(data []byte, now time.Time) (Result, error) {
	text := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	var r Result
	var err error
	if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
		r, err = parseJSON([]byte(text), now)
	} else {
		r, err = parseText(text, now)
	}
	if err == nil && len(r.Cookies)+r.Skipped == 0 {
		err = ErrNone
	}
	return r, err
}

type jsonCookie struct {
	Name           string          `json:"name"`
	Value          string          `json:"value"`
	Domain         string          `json:"domain"`
	Host           string          `json:"host"`
	HostOnly       *bool           `json:"hostOnly"`
	Path           string          `json:"path"`
	Expires        json.RawMessage `json:"expires"`
	ExpirationDate json.RawMessage `json:"expirationDate"`
	Expiry         json.RawMessage `json:"expiry"`
	Session        bool            `json:"session"`
	Secure         bool            `json:"secure"`
	HTTPOnly       bool            `json:"httpOnly"`
	SameSite       json.RawMessage `json:"sameSite"`
	PartitionKey   json.RawMessage `json:"partitionKey"`
}

func parseJSON(data []byte, now time.Time) (Result, error) {
	var r Result
	var list []json.RawMessage
	if json.Unmarshal(data, &list) != nil {
		var in struct {
			Cookies []json.RawMessage `json:"cookies"`
		}
		if json.Unmarshal(data, &in) != nil || in.Cookies == nil {
			return r, ErrFormat
		}
		list = in.Cookies
	}
	known := false
	for _, raw := range list {
		var j jsonCookie
		if json.Unmarshal(raw, &j) != nil {
			r.Skipped++
			continue
		}
		if j.Domain == "" {
			j.Domain = j.Host
		}
		known = known || j.Name != "" && j.Domain != ""
		if p := string(j.PartitionKey); p != "" && p != "null" && p != `""` {
			r.Skipped++
			continue
		}
		c := Cookie{Name: j.Name, Value: j.Value, Domain: j.Domain, Path: j.Path, Secure: j.Secure, HTTPOnly: j.HTTPOnly}
		if j.HostOnly != nil {
			c.Domain = strings.TrimPrefix(c.Domain, ".")
			if !*j.HostOnly {
				c.Domain = "." + c.Domain
			}
		}
		if !j.Session {
			for _, v := range []json.RawMessage{j.ExpirationDate, j.Expires, j.Expiry} {
				if c.Expires = jsonTime(v); !c.Expires.IsZero() {
					break
				}
			}
		}
		var same string
		_ = json.Unmarshal(j.SameSite, &same)
		c.SameSite = sameSite(same)
		r.add(c, now)
	}
	if len(list) > 0 && !known {
		return Result{}, ErrFormat
	}
	return r, nil
}

func sameSite(s string) string {
	switch strings.ToLower(s) {
	case "lax":
		return "lax"
	case "strict":
		return "strict"
	case "none", "no_restriction":
		return "none"
	}
	return ""
}

// jsonTime reads seconds or milliseconds since 1970, or a date.
func jsonTime(raw json.RawMessage) time.Time {
	var n float64
	if json.Unmarshal(raw, &n) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339, time.RFC1123} {
			if t, err := time.Parse(layout, s); err == nil {
				return t
			}
		}
		var err error
		if n, err = strconv.ParseFloat(s, 64); err != nil {
			return time.Time{}
		}
	}
	return unixTime(n)
}

func unixTime(n float64) time.Time {
	if n <= 0 {
		return time.Time{} // -1 and 0 are for a session
	}
	if n > 1e11 {
		n /= 1000
	}
	return time.Unix(int64(min(n, 253402300799)), 0)
}

func parseText(text string, now time.Time) (Result, error) {
	var r Result
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		only := false
		if rest, ok := strings.CutPrefix(line, "#HttpOnly_"); ok {
			line, only = rest, true
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.SplitN(line, "\t", 7)
		if len(f) < 6 {
			return Result{}, ErrFormat
		}
		if len(f) == 6 {
			f = append(f, "")
		}
		seconds, err := strconv.ParseFloat(f[4], 64)
		if err != nil {
			return Result{}, ErrFormat
		}
		domain := strings.TrimPrefix(f[0], ".")
		if strings.EqualFold(f[1], "TRUE") {
			domain = "." + domain
		}
		r.add(Cookie{Name: f[5], Value: f[6], Domain: domain, Path: f[2], Secure: strings.EqualFold(f[3], "TRUE"), HTTPOnly: only, Expires: unixTime(seconds)}, now)
	}
	return r, nil
}
