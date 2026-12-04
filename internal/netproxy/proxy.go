// Package netproxy resolves the user's network independently of model routing.
package netproxy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const DefaultNoProxy = "localhost,127.0.0.1,::1"
const PACNotice = "仅配置了 PAC 自动代理；Alcove 暂不支持 PAC，本次不使用代理"

type Settings struct {
	Mode string `json:"mode,omitempty"` // empty/system, manual, off
	URL  string `json:"url,omitempty"`
	// nil uses the default; a pointer to an empty string explicitly bypasses nothing.
	NoProxy *string `json:"noProxy,omitempty"`
}

type Values struct{ HTTP, HTTPS, NoProxy string }
type System struct {
	Values
	PAC bool
}
type Reader func(context.Context) (System, error)

func (s Settings) Validate() error {
	switch s.Mode {
	case "", "system", "off":
		return nil
	case "manual":
		return validateURL(s.URL)
	default:
		return errors.New("网络代理模式无效")
	}
}

func validateURL(raw string) error {
	// URL parser errors contain the original URL, including any password.
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("网络代理地址无效，请使用 http://host:port")
	}
	if u.Scheme != "http" {
		return errors.New("网络代理仅支持 http://host:port，不支持 HTTPS、SOCKS 或其它协议")
	}
	_, _, hostErr := net.SplitHostPort(u.Host)
	port, err := strconv.Atoi(u.Port())
	if hostErr != nil || u.Hostname() == "" || strings.ContainsAny(u.Hostname(), " \t\r\n") || err != nil || port < 1 || port > 65535 || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return errors.New("网络代理需要有效的主机与端口（1–65535），不能带路径、查询或片段")
	}
	return nil
}

// Resolve treats PAC-only as explicitly unavailable, never as an instruction to
// evaluate scripts or guess a local TUN port. A missing system proxy uses env.
func Resolve(ctx context.Context, s Settings, env []string, read Reader) (Values, string, error) {
	if err := s.Validate(); err != nil {
		return Values{}, "", err
	}
	switch s.Mode {
	case "off":
		return Values{}, "", nil
	case "manual":
		no := DefaultNoProxy
		if s.NoProxy != nil {
			no = *s.NoProxy
		}
		return Values{s.URL, s.URL, no}, "", nil
	}
	sys, err := read(ctx)
	notice := ""
	if err != nil {
		notice = "无法读取系统网络代理，使用 Alcove 环境变量"
	}
	if err == nil {
		if sys.HTTP != "" || sys.HTTPS != "" {
			for _, raw := range []string{sys.HTTP, sys.HTTPS} {
				if raw != "" {
					if err := validateURL(raw); err != nil {
						return Values{}, "", err
					}
				}
			}
			return sys.Values, "", nil
		}
		if sys.PAC {
			return Values{}, PACNotice, nil
		}
	}
	get := func(key string) string {
		for _, k := range []string{key, strings.ToLower(key)} {
			for i := len(env) - 1; i >= 0; i-- {
				if v, ok := strings.CutPrefix(env[i], k+"="); ok && v != "" {
					return v
				}
			}
		}
		return ""
	}
	all := get("ALL_PROXY")
	v := Values{HTTP: get("HTTP_PROXY"), HTTPS: get("HTTPS_PROXY"), NoProxy: get("NO_PROXY")}
	if v.HTTP == "" {
		v.HTTP = all
	}
	if v.HTTPS == "" {
		v.HTTPS = all
	}
	for _, raw := range []*string{&v.HTTP, &v.HTTPS} {
		if *raw == "" {
			continue
		}
		if !strings.Contains(*raw, "://") {
			*raw = "http://" + *raw
		}
		u, err := url.Parse(*raw)
		if err == nil && u.Scheme == "http" && u.Port() == "" {
			u.Host += ":80"
			*raw = u.String()
		}
		if err := validateURL(*raw); err != nil {
			return Values{}, notice, err
		}
	}
	return v, notice, nil
}

// IsVariable includes ALL_PROXY: leaving it behind would undo "off" or route
// a protocol that the selected system proxy deliberately left unconfigured.
func IsVariable(key string) bool {
	switch strings.ToUpper(key) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	return false
}
func Strip(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !IsVariable(k) {
			out = append(out, kv)
		}
	}
	return out
}
func (v Values) Env() []string {
	var out []string
	for _, p := range []struct{ k, v string }{{"HTTP_PROXY", v.HTTP}, {"HTTPS_PROXY", v.HTTPS}, {"NO_PROXY", v.NoProxy}} {
		if p.v != "" {
			out = append(out, p.k+"="+p.v, strings.ToLower(p.k)+"="+p.v)
		}
	}
	return out
}
func (v Values) Fingerprint() string {
	return fmt.Sprintf("\nproxy:%x", sha256.Sum256([]byte(v.HTTP+"\x00"+v.HTTPS+"\x00"+v.NoProxy)))
}

// UserinfoPattern finds the userinfo of an http(s) URL: every character url.Parse
// accepts there (RFC 3986 unreserved, sub-delims, ':', '%', '@'), plus JSON escapes
// such as \u0026, so a password with ' or & is caught raw or serialized.
var UserinfoPattern = regexp.MustCompile(`(?i)(https?://)(?:[a-z0-9\-._~!$&'()*+,;=:%@]|\\.)*@`)

var userinfo = UserinfoPattern

func Redact(text string) string { return userinfo.ReplaceAllString(text, "${1}[redacted]@") }

// ParseMacOS reads just the top-level effective dictionary. Scoped/supplemental
// dictionaries may describe other interfaces and must not override that route.
func ParseMacOS(output string) System {
	var s System
	fields := map[string]string{}
	var exceptions []string
	depth := 0
	inExceptions := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, "{") {
			if depth == 1 && strings.HasPrefix(line, "ExceptionsList :") {
				inExceptions = true
			}
			depth++
			continue
		}
		if line == "}" {
			depth--
			if depth == 1 {
				inExceptions = false
			}
			continue
		}
		key, val, ok := strings.Cut(line, " : ")
		if !ok {
			continue
		}
		if depth == 1 {
			fields[key] = val
		}
		if depth == 2 && inExceptions {
			exceptions = append(exceptions, val)
		}
	}
	for _, p := range []struct {
		prefix string
		dest   *string
	}{{"HTTP", &s.HTTP}, {"HTTPS", &s.HTTPS}} {
		if fields[p.prefix+"Enable"] == "1" {
			*p.dest = "http://" + proxyHost(fields[p.prefix+"Proxy"]) + ":" + fields[p.prefix+"Port"]
		}
	}
	s.NoProxy = strings.Join(exceptions, ",")
	s.PAC = fields["ProxyAutoConfigEnable"] == "1" || fields["ProxyAutoDiscoveryEnable"] == "1"
	return s
}
func proxyHost(host string) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]"
	}
	return host
}

// ParseWinINET accepts the single-server and protocol=server registry forms.
func ParseWinINET(enabled bool, server, overrides string, pac bool) System {
	s := System{PAC: pac}
	if !enabled {
		return s
	}
	addr := func(raw string) string {
		if raw != "" && !strings.Contains(raw, "://") {
			return "http://" + raw
		}
		return raw
	}
	if !strings.Contains(server, "=") {
		s.HTTP, s.HTTPS = addr(strings.TrimSpace(server)), addr(strings.TrimSpace(server))
	} else {
		for _, entry := range strings.Split(server, ";") {
			key, val, _ := strings.Cut(strings.TrimSpace(entry), "=")
			switch strings.ToLower(key) {
			case "http":
				s.HTTP = addr(strings.TrimSpace(val))
			case "https":
				s.HTTPS = addr(strings.TrimSpace(val))
			}
		}
	}
	var rules []string
	for _, rule := range strings.Split(overrides, ";") {
		if rule = strings.TrimSpace(rule); rule != "" {
			rules = append(rules, rule)
		}
	}
	s.NoProxy = strings.Join(rules, ",")
	return s
}
