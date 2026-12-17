package speech

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// guarded is client for requests that carry a key, a recording or dictated
// text: it follows a redirect only within the origin the request was meant
// for. A 307 or 308 would otherwise send the body again, and a header such as
// x-api-key with it, to whatever host the answer names.
func guarded(client *http.Client) *http.Client {
	var cp http.Client
	if client != nil {
		cp = *client
	}
	cp.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !sameOrigin(next.URL, via[0].URL) {
			return http.ErrUseLastResponse
		}
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		return nil
	}
	return &cp
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && portOf(a) == portOf(b)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

// redirected is the error of an answer that pointed at another origin.
func redirected(res *http.Response) error {
	if res.StatusCode < 300 || res.StatusCode > 399 {
		return nil
	}
	to := "另一个地址"
	if u, err := res.Location(); err == nil {
		to = u.Host
	}
	return fmt.Errorf("接口要求跳转到 %s，为避免泄露密钥和内容已停止，请直接填写正确的接口地址", to)
}

// serviceURL parses the address of a service that gets keys, recordings or
// text. Plain http is for this computer and the local network only.
func serviceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("接口地址无效，应类似 https://api.openai.com/v1")
	}
	switch {
	case u.User != nil:
		return nil, errors.New("请不要在接口地址里写用户名或密码，密钥填在「API 密钥」里")
	case u.Scheme == "https":
	case u.Scheme == "http" && localHost(u.Hostname()):
	case u.Scheme == "http":
		return nil, errors.New("公网接口必须使用 https://，http:// 只能用于本机或局域网")
	default:
		return nil, errors.New("接口地址必须以 https:// 或 http:// 开头")
	}
	return u, nil
}

// localHost reports whether a host is this computer or on the local network.
func localHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal")
}
