package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Password = "Password" // HTTP Basic with an empty username
	Bearer   = "Bearer"
	Basic    = "Basic"
	APIKey   = "X-API-Key"
)

func (e Entry) validateURL() error {
	if e.URL == "" {
		return nil
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" ||
		len(e.URL) > 512 || strings.IndexFunc(e.URL, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return errors.New("请填写完整的 HTTPS 接口地址，不含账号、密码或片段")
	}
	return nil
}

// ValidateRequest permits only fixed native fields, never model-supplied
// widgets, prompts, hidden values or arbitrary actions.
func (e Entry) ValidateRequest() error {
	if !validName.MatchString(e.Name) {
		return errors.New("名称限 1–48 个字，可用文字、数字、点、横线和下划线")
	}
	switch e.Auth {
	case Password, Basic, Bearer, APIKey:
	default:
		return errors.New("不支持的凭证类型")
	}
	return e.validateURL()
}

func (e Entry) validate() error {
	if err := e.ValidateRequest(); err != nil {
		return err
	}
	switch e.Auth {
	case Basic:
		if strings.TrimSpace(e.User) == "" || strings.Contains(e.User, ":") || strings.IndexFunc(e.User, unicode.IsControl) >= 0 {
			return errors.New("请填写不含冒号的用户名")
		}
	case Password, Bearer, APIKey:
		if e.User != "" {
			return errors.New("此凭证类型无需用户名")
		}
	default:
		return errors.New("请选择凭证类型")
	}
	return nil
}

// A non-empty Preview is a separate decision to share exactly this response
// with the model. It is never a request to issue another network operation.
type Review struct {
	Workspace, Session string
	Entry              Entry
	Preview            string
	Collect            bool // ask the desktop to collect only the fields of Entry.Auth
	UnlockOnly         bool // resume a named operation after a local unlock
}

type Confirm func(context.Context, Review) bool

var errDenied = errors.New("未授权本次保险库调用")

// Use only accepts a local alias, never a URL, arbitrary headers or command.
func (s *Store) Use(ctx context.Context, ws, session, name string, confirm Confirm) (string, error) {
	return s.use(ctx, ws, session, name, confirm, nil)
}

func (s *Store) lookup(ws, name string, rev uint64, withValue bool) (Entry, []byte, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if withValue && rev != s.revision {
		return Entry{}, nil, 0, errChanged
	}
	rows, err := s.records()
	if err != nil {
		return Entry{}, nil, 0, err
	}
	defer wipe(rows)
	i := find(rows, ws, name)
	if i < 0 {
		return Entry{}, nil, 0, errors.New("当前工作区没有此凭证，请用户从「＋」打开保险库")
	}
	var secret []byte
	if withValue {
		secret = bytes.Clone(rows[i].Secret)
		s.touch()
	}
	return rows[i].Entry, secret, s.revision, nil
}

func (s *Store) use(ctx context.Context, ws, session, name string, confirm Confirm, transport http.RoundTripper) (string, error) {
	if confirm == nil || ws == "" || session == "" || !validName.MatchString(name) || ctx.Err() != nil {
		return "", errDenied
	}
	if !s.Unlocked() {
		if !s.Exists() {
			return "", errors.New("尚未创建保险库，请用 alcove_vault_request 请求录入")
		}
		if !confirm(ctx, Review{Workspace: ws, Session: session, Entry: Entry{Name: name}, UnlockOnly: true}) || ctx.Err() != nil {
			return "", errDenied
		}
	}
	e, _, rev, err := s.lookup(ws, name, 0, false)
	if err != nil {
		return "", err
	}
	if err = e.validate(); err != nil {
		return "", err
	}
	if e.URL == "" {
		return "", errors.New("凭证尚未绑定 HTTPS 地址，请用户在保险库中绑定后再调用")
	}
	review := Review{Workspace: ws, Session: session, Entry: e}
	if !confirm(ctx, review) || ctx.Err() != nil {
		return "", errDenied
	}
	_, secret, _, err := s.lookup(ws, name, rev, true)
	if err != nil {
		return "", err
	}
	status, preview, err := fetch(ctx, transport, e, secret)
	clear(secret)
	if err != nil || preview == "" {
		return status, err
	}
	review.Preview = preview
	if ctx.Err() == nil && s.current(rev) && confirm(ctx, review) && ctx.Err() == nil && s.current(rev) {
		return status + "\n" + preview, nil
	}
	return status, nil
}

func (s *Store) current(rev uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unlocked() && rev == s.revision
}

func fetch(ctx context.Context, transport http.RoundTripper, e Entry, secret []byte) (string, string, error) {
	failed := errors.New("保险库请求未完成，请检查接口和网络")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.URL, nil)
	if err != nil {
		return "", "", failed
	}
	switch e.Auth {
	case Basic, Password:
		req.SetBasicAuth(e.User, string(secret))
	case Bearer:
		req.Header.Set("Authorization", "Bearer "+string(secret))
	case APIKey:
		req.Header.Set(APIKey, string(secret))
	default:
		return "", "", errDenied
	}
	client := http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", failed
	}
	defer resp.Body.Close()
	status := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return status, "", nil
	}
	// Never pass headers, error pages, reflected credentials or truncated data
	// through to the reviewer. The entire remaining text needs explicit consent.
	const limit = 8192
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(b)
	if err != nil || len(b) > limit || !utf8.Valid(b) || bytes.IndexFunc(b, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' || unicode.Is(unicode.Cf, r)
	}) >= 0 {
		return status, "", nil
	}
	for _, v := range []string{string(secret), base64.StdEncoding.EncodeToString(secret), strings.TrimPrefix(req.Header.Get("Authorization"), "Basic "), url.QueryEscape(string(secret)), url.PathEscape(string(secret))} {
		if v != "" && bytes.Contains(b, []byte(v)) {
			return status, "", nil
		}
	}
	return status, string(b), nil
}
