package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// APIError is a structured HTTP or GraphQL failure returned by a tracker.
type APIError struct {
	Provider   Provider
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	name := ProviderLabel(e.Provider)
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s 接口返回 %d：%s", name, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s：%s", name, e.Message)
}

// IsAuthError reports whether err indicates an expired, missing, or rejected token.
func IsAuthError(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.StatusCode == http.StatusUnauthorized || ae.StatusCode == http.StatusForbidden
	}
	return false
}

// ClientOptions configures a constructed Client (used by app and tests).
type ClientOptions struct {
	HTTPClient *http.Client
	CLIRunner  CLIRunner
}

// NewClient constructs a Client for src using creds and opts.
func NewClient(src SourceConfig, creds Credentials, opts ClientOptions) (Client, error) {
	hc := guardRedirects(opts.HTTPClient)
	switch src.Provider {
	case ProviderGitHub:
		return &GitHubClient{src: src, creds: creds, hc: hc, runner: opts.CLIRunner}, nil
	case ProviderGitLab:
		return &GitLabClient{src: src, creds: creds, hc: hc, runner: opts.CLIRunner}, nil
	case ProviderLinear:
		return &LinearClient{src: src, creds: creds, hc: hc}, nil
	case ProviderJira:
		return &JiraClient{src: src, creds: creds, hc: hc}, nil
	case ProviderGitea:
		return &GiteaClient{src: src, creds: creds, hc: hc}, nil
	default:
		return nil, fmt.Errorf("不支持的 Issue 来源：%s", src.Provider)
	}
}

// errRedirect is a tracker answering with a redirect that would take the token,
// or a write, somewhere the user did not name.
type errRedirect struct{ reason string }

func (e *errRedirect) Error() string { return e.reason }

// guardRedirects copies hc so that a redirect is followed only within the same
// origin: every request carries the source's token, which belongs to that
// service alone. A write turned into a GET by a 301 or 302 is refused too,
// since following it would look like a success without having written anything.
func guardRedirects(hc *http.Client) *http.Client {
	guarded := http.Client{Timeout: 25 * time.Second}
	if hc != nil {
		guarded = *hc
	}
	guarded.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		first := via[0]
		if !strings.EqualFold(next.URL.Scheme, first.URL.Scheme) || !strings.EqualFold(next.URL.Host, first.URL.Host) {
			return &errRedirect{fmt.Sprintf("服务把请求转到了另一个地址（%s://%s），为了不把令牌交给它，已停下；请核对服务地址", next.URL.Scheme, next.URL.Host)}
		}
		if next.Method != first.Method {
			return &errRedirect{"服务把这次修改转成了读取，没有写入；仓库或项目可能改名了，请更新目标"}
		}
		if len(via) >= 10 {
			return &errRedirect{"服务重定向次数过多"}
		}
		return nil
	}
	return &guarded
}

// maxPages bounds how many pages one listing reads, so that a service that
// never ends its pages cannot hold a request forever.
const maxPages = 50

// allPages collects every page fetch returns, starting at 1. cut reports that
// maxPages was reached with more left.
func allPages[T any](fetch func(page int) (items []T, more bool, err error)) (all []T, cut bool, err error) {
	for page := 1; ; page++ {
		if page > maxPages {
			return all, true, nil
		}
		items, more, err := fetch(page)
		if err != nil {
			return all, false, err
		}
		all = append(all, items...)
		if !more || len(items) == 0 {
			return all, false, nil
		}
	}
}

// commentsNote is what an issue says when its comments did not all come.
func commentsNote(n int, cut bool, err error) string {
	switch {
	case err != nil && n > 0:
		return fmt.Sprintf("只读到前 %d 条评论：%v", n, err)
	case err != nil:
		return err.Error()
	case cut:
		return fmt.Sprintf("评论太多，只显示前 %d 条", n)
	}
	return ""
}

func doJSON(ctx context.Context, hc *http.Client, provider Provider, method, rawURL string, headers map[string]string, reqBody any, out any) (http.Header, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "Alcove-Issues")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		var refused *errRedirect
		if errors.As(err, &refused) {
			return nil, &APIError{Provider: provider, Message: refused.reason}
		}
		return nil, fmt.Errorf("连接 %s 失败：%w", ProviderLabel(provider), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.Header, err
	}
	if resp.StatusCode/100 != 2 {
		return resp.Header, &APIError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			Message:    extractErrorMessage(data, resp.StatusCode),
		}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.Header, fmt.Errorf("%s 返回的 JSON 无法解析：%w", ProviderLabel(provider), err)
		}
	}
	return resp.Header, nil
}

func extractErrorMessage(body []byte, status int) string {
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		for _, k := range []string{"message", "error", "error_description"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		if errs, ok := m["errorMessages"].([]any); ok && len(errs) > 0 {
			var parts []string
			for _, e := range errs {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "；")
			}
		}
		if errs, ok := m["errors"].([]any); ok && len(errs) > 0 {
			var parts []string
			for _, e := range errs {
				switch v := e.(type) {
				case string:
					parts = append(parts, v)
				case map[string]any:
					if msg, ok := v["message"].(string); ok && msg != "" {
						parts = append(parts, msg)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "；")
			}
		}
		if errs, ok := m["errors"].(map[string]any); ok && len(errs) > 0 {
			var parts []string
			for k, v := range errs {
				parts = append(parts, fmt.Sprintf("%s: %v", k, v))
			}
			if len(parts) > 0 {
				return strings.Join(parts, "；")
			}
		}
	}
	txt := strings.TrimSpace(string(body))
	if txt != "" && len(txt) < 300 {
		return txt
	}
	return http.StatusText(status)
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func formatCompactFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func splitOwnerRepo(target string) (owner, repo string, ok bool) {
	target = strings.Trim(strings.TrimSpace(target), "/")
	target = strings.TrimSuffix(target, ".git")
	i := strings.IndexByte(target, '/')
	if i <= 0 || i >= len(target)-1 {
		return "", "", false
	}
	owner, repo = target[:i], target[i+1:]
	if strings.ContainsRune(repo, '/') {
		return "", "", false
	}
	return owner, repo, true
}

func parseIssueNumber(key string) (int, error) {
	key = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "#"))
	n, err := strconv.Atoi(key)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("无效的 Issue 编号：%q", key)
	}
	return n, nil
}

func applyStringListDelta(current []string, replace *[]string, add, remove []string) []string {
	if replace != nil {
		out := make([]string, 0, len(*replace))
		seen := map[string]bool{}
		for _, v := range *replace {
			v = strings.TrimSpace(v)
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		return out
	}
	rm := map[string]bool{}
	for _, v := range remove {
		rm[strings.ToLower(strings.TrimSpace(v))] = true
	}
	out := make([]string, 0, len(current)+len(add))
	seen := map[string]bool{}
	for _, v := range current {
		v = strings.TrimSpace(v)
		if v == "" || rm[strings.ToLower(v)] || seen[strings.ToLower(v)] {
			continue
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	for _, v := range add {
		v = strings.TrimSpace(v)
		if v == "" || rm[strings.ToLower(v)] || seen[strings.ToLower(v)] {
			continue
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	return out
}
