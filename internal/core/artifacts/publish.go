package artifacts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// HTTPDoer is the part of *http.Client the publisher needs.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Publish targets.
const (
	TargetNone = "none"
	TargetS3   = "s3"
	TargetGist = "gist"
)

const (
	s3SecretKey    = "artifact-publish/s3-secret-access-key"
	gistTokenKey   = "artifact-publish/gist-token"
	defaultGistAPI = "https://api.github.com"
	publishTimeout = 30 * time.Second
)

// S3Config is a user-configured S3-compatible bucket.
type S3Config struct {
	Endpoint      string `json:"endpoint"`
	Bucket        string `json:"bucket"`
	Region        string `json:"region,omitempty"`
	AccessKeyID   string `json:"accessKeyId,omitempty"`
	PublicBaseURL string `json:"publicBaseUrl,omitempty"`
	Prefix        string `json:"prefix,omitempty"`
}

// GistConfig is a user-configured GitHub Gist target.
type GistConfig struct {
	APIBaseURL string `json:"apiBaseUrl,omitempty"`
	Public     bool   `json:"public,omitempty"`
	FileName   string `json:"fileName,omitempty"`
}

// PublishConfig is the artifact publishing configuration. Credentials are
// kept in the system credential store and reported only as present/absent.
type PublishConfig struct {
	Version      int        `json:"version,omitempty"`
	Target       string     `json:"target"`
	S3           S3Config   `json:"s3"`
	Gist         GistConfig `json:"gist"`
	HasS3Secret  bool       `json:"-"`
	HasGistToken bool       `json:"-"`
}

func (s *Store) publishPath() string { return filepath.Join(s.Dir, "publish.json") }

func (s *Store) httpClient() HTTPDoer {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return http.DefaultClient
}

func validateHTTPURL(raw, label string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("%s不能为空", label)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%s必须是 http:// 或 https:// 地址", label)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s不能包含账号、查询参数或锚点", label)
	}
	return raw, nil
}

func normalizePublishConfig(c PublishConfig) (PublishConfig, error) {
	c.Target = strings.ToLower(strings.TrimSpace(c.Target))
	switch c.Target {
	case "", TargetNone:
		c.Target = TargetNone
	case TargetS3, TargetGist:
	default:
		return c, &Error{Msg: "不支持的发布目标"}
	}
	c.S3.Endpoint = strings.TrimSpace(c.S3.Endpoint)
	c.S3.Bucket = strings.TrimSpace(c.S3.Bucket)
	c.S3.Region = strings.TrimSpace(c.S3.Region)
	c.S3.AccessKeyID = strings.TrimSpace(c.S3.AccessKeyID)
	c.S3.PublicBaseURL = strings.TrimSpace(c.S3.PublicBaseURL)
	c.S3.Prefix = strings.Trim(strings.TrimSpace(c.S3.Prefix), "/")
	c.Gist.APIBaseURL = strings.TrimRight(strings.TrimSpace(c.Gist.APIBaseURL), "/")
	c.Gist.FileName = strings.TrimSpace(c.Gist.FileName)
	if c.Target == TargetS3 {
		var err error
		if c.S3.Endpoint, err = validateHTTPURL(c.S3.Endpoint, "S3 Endpoint"); err != nil {
			return c, err
		}
		if c.S3.Bucket == "" || strings.ContainsAny(c.S3.Bucket, `/\`+"\x00\r\n") {
			return c, &Error{Msg: "S3 Bucket 不能为空，也不能包含斜杠或控制字符"}
		}
		if c.S3.Region == "" {
			c.S3.Region = "us-east-1"
		}
		if strings.ContainsAny(c.S3.Region, `/\`+"\x00\r\n ") {
			return c, &Error{Msg: "S3 区域格式不正确"}
		}
		if c.S3.AccessKeyID == "" || strings.ContainsAny(c.S3.AccessKeyID, "\x00\r\n") {
			return c, &Error{Msg: "S3 Access Key ID 不能为空"}
		}
		if c.S3.PublicBaseURL != "" {
			var err error
			if c.S3.PublicBaseURL, err = validateHTTPURL(c.S3.PublicBaseURL, "公开访问地址"); err != nil {
				return c, err
			}
		}
		for _, seg := range strings.Split(c.S3.Prefix, "/") {
			if seg == ".." || seg == "." {
				return c, &Error{Msg: "S3 前缀不能包含 . 或 .."}
			}
		}
	}
	if c.Target == TargetGist {
		if c.Gist.APIBaseURL == "" {
			c.Gist.APIBaseURL = defaultGistAPI
		}
		var err error
		if c.Gist.APIBaseURL, err = validateHTTPURL(c.Gist.APIBaseURL, "Gist API 地址"); err != nil {
			return c, err
		}
		if c.Gist.FileName != "" {
			if strings.ContainsAny(c.Gist.FileName, `/\`+"\x00\r\n") || c.Gist.FileName == "." || c.Gist.FileName == ".." {
				return c, &Error{Msg: "Gist 文件名不能包含斜杠或控制字符"}
			}
		}
	}
	c.Version = 1
	return c, nil
}

func readRawObject(path string) (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, fmt.Errorf("读取发布配置失败：%w", err)
	}
	if top == nil {
		top = map[string]json.RawMessage{}
	}
	return top, nil
}

func mergeObjectFields(existing json.RawMessage, fresh any, drop []string) (json.RawMessage, error) {
	merged := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 && !bytes.Equal(bytes.TrimSpace(existing), []byte("null")) {
		if err := json.Unmarshal(existing, &merged); err != nil {
			return nil, fmt.Errorf("读取已有发布配置失败：%w", err)
		}
	}
	for _, k := range drop {
		delete(merged, k)
	}
	b, err := json.Marshal(fresh)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	for k, v := range fields {
		merged[k] = v
	}
	return json.Marshal(merged)
}

// PublishConfig reads the publishing target and whether credentials exist.
func (s *Store) PublishConfig() (PublishConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readPublishConfigLocked()
}

func (s *Store) readPublishConfigLocked() (PublishConfig, error) {
	var cfg PublishConfig
	top, err := readRawObject(s.publishPath())
	if err != nil {
		return cfg, err
	}
	if raw, ok := top["target"]; ok {
		_ = json.Unmarshal(raw, &cfg.Target)
	}
	if raw, ok := top["s3"]; ok {
		_ = json.Unmarshal(raw, &cfg.S3)
	}
	if raw, ok := top["gist"]; ok {
		_ = json.Unmarshal(raw, &cfg.Gist)
	}
	if cfg.Target == "" {
		cfg.Target = TargetNone
	}
	if cfg.Gist.APIBaseURL == "" {
		cfg.Gist.APIBaseURL = defaultGistAPI
	}
	if s.Secrets != nil {
		if _, err := s.Secrets.Get(s3SecretKey); err == nil {
			cfg.HasS3Secret = true
		}
		if _, err := s.Secrets.Get(gistTokenKey); err == nil {
			cfg.HasGistToken = true
		}
	}
	cfg.Version = 1
	return cfg, nil
}

// SavePublishConfig validates and stores cfg. Empty s3Secret/gistToken keep
// an existing credential; a new value replaces it in the SecretStore.
func (s *Store) SavePublishConfig(cfg PublishConfig, s3Secret, gistToken string) error {
	normalized, err := normalizePublishConfig(cfg)
	if err != nil {
		return err
	}
	if s.Secrets == nil {
		return &Error{Msg: "没有可用的系统凭据存储"}
	}
	if normalized.Target == TargetS3 {
		if s3Secret == "" {
			if _, err := s.Secrets.Get(s3SecretKey); err != nil {
				return &Error{Msg: "请填写 S3 Secret Access Key"}
			}
		}
	}
	if normalized.Target == TargetGist {
		if gistToken == "" {
			if _, err := s.Secrets.Get(gistTokenKey); err != nil {
				return &Error{Msg: "请填写 GitHub Token"}
			}
		}
	}
	if s3Secret != "" {
		if err := s.Secrets.Set(s3SecretKey, []byte(s3Secret)); err != nil {
			return fmt.Errorf("保存 S3 Secret Access Key 失败：%w", err)
		}
	}
	if gistToken != "" {
		if err := s.Secrets.Set(gistTokenKey, []byte(gistToken)); err != nil {
			return fmt.Errorf("保存 GitHub Token 失败：%w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.publishPath()
	top, err := readRawObject(path)
	if err != nil {
		return err
	}
	s3Raw, err := mergeObjectFields(top["s3"], normalized.S3, []string{"endpoint", "bucket", "region", "accessKeyId", "publicBaseUrl", "prefix"})
	if err != nil {
		return err
	}
	gistRaw, err := mergeObjectFields(top["gist"], normalized.Gist, []string{"apiBaseUrl", "public", "fileName"})
	if err != nil {
		return err
	}
	top["version"] = json.RawMessage("1")
	targetRaw, _ := json.Marshal(normalized.Target)
	top["target"] = targetRaw
	top["s3"] = s3Raw
	top["gist"] = gistRaw
	if err := backupPath(path); err != nil {
		return fmt.Errorf("备份发布配置失败：%w", err)
	}
	b, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return fsutil.WriteFile(path, b, 0o600)
}

// ClearPublishConfig turns publishing off and removes both stored
// credentials. Unknown fields in the file are kept.
func (s *Store) ClearPublishConfig() error {
	s.mu.Lock()
	path := s.publishPath()
	top, err := readRawObject(path)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	top["version"] = json.RawMessage("1")
	top["target"] = json.RawMessage(`"none"`)
	s3Raw, err := mergeObjectFields(top["s3"], S3Config{}, []string{"endpoint", "bucket", "region", "accessKeyId", "publicBaseUrl", "prefix"})
	if err != nil {
		s.mu.Unlock()
		return err
	}
	gistRaw, err := mergeObjectFields(top["gist"], GistConfig{}, []string{"apiBaseUrl", "public", "fileName"})
	if err != nil {
		s.mu.Unlock()
		return err
	}
	top["s3"] = s3Raw
	top["gist"] = gistRaw
	if err := backupPath(path); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("备份发布配置失败：%w", err)
	}
	b, err := json.MarshalIndent(top, "", "  ")
	if err == nil {
		err = fsutil.WriteFile(path, append(b, '\n'), 0o600)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.Secrets != nil {
		for _, key := range []string{s3SecretKey, gistTokenKey} {
			if err := s.Secrets.Delete(key); err != nil && !errors.Is(err, credentials.ErrNotFound) {
				return fmt.Errorf("清除已保存的凭据失败：%w", err)
			}
		}
	}
	return nil
}

func joinS3Key(parts ...string) string {
	var out []string
	for _, p := range parts {
		p = strings.Trim(p, "/")
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "/")
}

func awsEncode(s string) string {
	const hexChars = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexChars[ch>>4])
			b.WriteByte(hexChars[ch&0x0f])
		}
	}
	return b.String()
}

func encodeS3Path(p string) string {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		segs[i] = awsEncode(seg)
	}
	return strings.Join(segs, "/")
}

func s3ObjectURL(endpoint, bucket, key string) string {
	return strings.TrimRight(endpoint, "/") + "/" + awsEncode(bucket) + "/" + encodeS3Path(key)
}

func s3PublicURL(cfg S3Config, key string) string {
	if cfg.PublicBaseURL != "" {
		return strings.TrimRight(cfg.PublicBaseURL, "/") + "/" + encodeS3Path(key)
	}
	return s3ObjectURL(cfg.Endpoint, cfg.Bucket, key)
}

func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// signS3V4 signs req in place with AWS Signature Version 4 for S3.
func signS3V4(req *http.Request, body []byte, accessKey, secretKey, region string, at time.Time) {
	at = at.UTC()
	amzDate := at.Format("20060102T150405Z")
	date := at.Format("20060102")
	payloadHash := sha256Hex(body)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if req.Host == "" {
		req.Host = req.URL.Host
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	canonicalURI := "/"
	if req.URL.Path != "" {
		canonicalURI = encodeS3Path(req.URL.Path)
		if !strings.HasPrefix(canonicalURI, "/") {
			canonicalURI = "/" + canonicalURI
		}
	}
	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headers["content-type"] = strings.TrimSpace(ct)
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		canonHeaders.WriteString(n)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(headers[n])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	key := hmacSHA256([]byte("AWS4"+secretKey), []byte(date))
	key = hmacSHA256(key, []byte(region))
	key = hmacSHA256(key, []byte("s3"))
	key = hmacSHA256(key, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(key, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+signature)
}

func (s *Store) s3Request(ctx context.Context, method, objectURL string, body []byte, contentType, accessKey, secretKey, region string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, objectURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	signS3V4(req, body, accessKey, secretKey, region, s.now())
	return s.httpClient().Do(req)
}

func readErrorBody(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(b))
	var msg struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &msg) == nil && msg.Message != "" {
		text = msg.Message
	}
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
}

func (s *Store) s3Secret() (string, error) {
	if s.Secrets == nil {
		return "", &Error{Msg: "没有可用的系统凭据存储"}
	}
	b, err := s.Secrets.Get(s3SecretKey)
	if errors.Is(err, credentials.ErrNotFound) {
		return "", &Error{Msg: "还没有保存 S3 Secret Access Key"}
	}
	if err != nil {
		return "", fmt.Errorf("读取 S3 凭据失败：%w", err)
	}
	return string(b), nil
}

func (s *Store) gistToken() (string, error) {
	if s.Secrets == nil {
		return "", &Error{Msg: "没有可用的系统凭据存储"}
	}
	b, err := s.Secrets.Get(gistTokenKey)
	if errors.Is(err, credentials.ErrNotFound) {
		return "", &Error{Msg: "还没有保存 GitHub Token"}
	}
	if err != nil {
		return "", fmt.Errorf("读取 GitHub 凭据失败：%w", err)
	}
	return string(b), nil
}

func removePublications(a *Artifact, match func(Publication) bool) []Publication {
	var removed []Publication
	out := a.Publications[:0]
	for _, p := range a.Publications {
		if match(p) {
			removed = append(removed, p)
			continue
		}
		out = append(out, p)
	}
	a.Publications = out
	return removed
}

func samePublication(a, b Publication) bool {
	return a.Target == b.Target && a.RemoteID == b.RemoteID &&
		a.Endpoint == b.Endpoint && a.Bucket == b.Bucket &&
		a.APIBaseURL == b.APIBaseURL && a.Version == b.Version
}

// Publish uploads version n of an artifact to the configured target and
// records the live publication.
func (s *Store) Publish(ctx context.Context, id string, n int) (Publication, error) {
	return s.PublishTo(ctx, id, n, "")
}

// PublishTo publishes only when the configured target still equals
// expectedTarget, so a confirmation shown for one target cannot upload to
// another. An empty expectedTarget accepts whatever is configured.
func (s *Store) PublishTo(ctx context.Context, id string, n int, expectedTarget string) (Publication, error) {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	a, ok, err := s.Get(id)
	if err != nil {
		return Publication{}, err
	}
	if !ok {
		return Publication{}, &Error{Msg: "成果不存在"}
	}
	if _, ok := a.FindVersion(n); !ok {
		return Publication{}, &Error{Msg: "找不到这个成果版本"}
	}
	cfg, err := s.PublishConfig()
	if err != nil {
		return Publication{}, err
	}
	if cfg.Target == "" || cfg.Target == TargetNone {
		return Publication{}, &Error{Msg: "还没有配置发布目标，请先在成果页设置 S3 或 GitHub Gist"}
	}
	if expectedTarget != "" && cfg.Target != expectedTarget {
		return Publication{}, &Error{Msg: "发布设置已变化，请重新确认发布目标"}
	}
	fileName, htmlBytes, err := s.ExportFile(id, n)
	if err != nil {
		return Publication{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	var pub Publication
	var dropGistIDs []string
	switch cfg.Target {
	case TargetS3:
		pub, err = s.publishS3(ctx, a, n, cfg, fileName, htmlBytes)
	case TargetGist:
		pub, dropGistIDs, err = s.publishGist(ctx, a, n, cfg, fileName, htmlBytes)
	default:
		return Publication{}, &Error{Msg: "不支持的发布目标"}
	}
	if err != nil {
		return Publication{}, err
	}
	if _, err := s.updateArtifact(id, func(a *Artifact) error {
		switch cfg.Target {
		case TargetS3:
			removePublications(a, func(p Publication) bool {
				return p.Target == TargetS3 && p.RemoteID == pub.RemoteID && p.Endpoint == pub.Endpoint && p.Bucket == pub.Bucket
			})
		case TargetGist:
			drop := map[string]bool{}
			for _, rid := range dropGistIDs {
				drop[rid] = true
			}
			if len(drop) > 0 {
				removePublications(a, func(p Publication) bool {
					return p.Target == TargetGist && drop[p.RemoteID]
				})
			}
		}
		a.Publications = append(a.Publications, pub)
		return nil
	}); err != nil {
		return Publication{}, err
	}
	return pub, nil
}

func (s *Store) publishS3(ctx context.Context, a Artifact, n int, cfg PublishConfig, fileName string, htmlBytes []byte) (Publication, error) {
	secret, err := s.s3Secret()
	if err != nil {
		return Publication{}, err
	}
	key := joinS3Key(cfg.S3.Prefix, a.ID, fmt.Sprintf("v%d", n), fileName)
	resp, err := s.s3Request(ctx, http.MethodPut, s3ObjectURL(cfg.S3.Endpoint, cfg.S3.Bucket, key), htmlBytes, "text/html; charset=utf-8", cfg.S3.AccessKeyID, secret, cfg.S3.Region)
	if err != nil {
		return Publication{}, &Error{Msg: "发布到 S3 失败：" + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := readErrorBody(resp)
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return Publication{}, &Error{Msg: "发布到 S3 失败：" + detail}
	}
	return Publication{
		Target:      TargetS3,
		RemoteID:    key,
		RemoteName:  fileName,
		URL:         s3PublicURL(cfg.S3, key),
		Version:     n,
		PublishedAt: s.now(),
		Endpoint:    cfg.S3.Endpoint,
		Bucket:      cfg.S3.Bucket,
		Region:      cfg.S3.Region,
		AccessKeyID: cfg.S3.AccessKeyID,
	}, nil
}

type gistResponse struct {
	ID      string `json:"id"`
	HTMLURL string `json:"html_url"`
	Owner   *struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	} `json:"owner,omitempty"`
}

func gistTokenFingerprint(token string) string {
	return sha256Hex([]byte(token))
}

func (s *Store) gistRequest(ctx context.Context, method, apiBase, token, id string, body []byte) (*http.Response, error) {
	u := strings.TrimRight(apiBase, "/") + "/gists"
	if id != "" {
		u += "/" + url.PathEscape(id)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Alcove")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.httpClient().Do(req)
}

func (s *Store) gistCurrentAccount(ctx context.Context, apiBase, token string) (int64, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/user", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Alcove")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := readErrorBody(resp)
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return 0, "", errors.New(detail)
	}
	var out struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return 0, "", err
	}
	if out.ID == 0 && out.Login == "" {
		return 0, "", errors.New("GitHub 没有返回账号信息")
	}
	return out.ID, out.Login, nil
}

func gistAccountLabel(id int64, login string) string {
	if login != "" && id != 0 {
		return fmt.Sprintf("%s（%d）", login, id)
	}
	if login != "" {
		return login
	}
	if id != 0 {
		return fmt.Sprintf("%d", id)
	}
	return "未知账号"
}

// gistMissingIsWithdrawn decides whether a Gist 404 can be trusted as
// "already gone". The same token proves the same GitHub account; a changed
// token is only safe when the recorded account matches the current one.
// Old records without account identity cannot be verified and stay
// unretracted with an explanation rather than being silently dropped.
func (s *Store) gistMissingIsWithdrawn(ctx context.Context, apiBase, token string, pub Publication) error {
	if pub.GistTokenHash != "" && pub.GistTokenHash == gistTokenFingerprint(token) {
		return nil
	}
	hasAccount := pub.GistAccountID != 0 || pub.GistAccount != ""
	if hasAccount {
		id, login, err := s.gistCurrentAccount(ctx, apiBase, token)
		if err != nil {
			return fmt.Errorf("Gist 返回 404，但当前 GitHub 账号无法确认（%v）；发布时的账号是 %s，不能当作已撤回", err, gistAccountLabel(pub.GistAccountID, pub.GistAccount))
		}
		same := false
		if pub.GistAccountID != 0 && id != 0 {
			same = pub.GistAccountID == id
		} else {
			same = pub.GistAccount != "" && strings.EqualFold(pub.GistAccount, login)
		}
		if same {
			return nil
		}
		return fmt.Errorf("Gist 返回 404：当前 GitHub 账号 %s 不是发布时的账号 %s；旧 Gist 可能仍可访问，不能当作已撤回", gistAccountLabel(id, login), gistAccountLabel(pub.GistAccountID, pub.GistAccount))
	}
	if pub.GistTokenHash != "" {
		// Different token and no account saved: say which account the
		// current token belongs to when possible, but never treat it as gone.
		if id, login, err := s.gistCurrentAccount(ctx, apiBase, token); err == nil {
			return fmt.Errorf("Gist 返回 404：当前使用 GitHub 账号 %s，但发布记录没有保存发布时的账号，无法确认旧 Gist 是否已撤回", gistAccountLabel(id, login))
		}
		return errors.New("Gist 返回 404：当前 GitHub Token 与发布时不同，发布记录也没有保存账号信息，无法确认旧 Gist 是否已撤回")
	}
	return errors.New("Gist 返回 404：这条发布记录较早，没有保存 GitHub 账号或令牌信息，无法确认当前账号是否为发布时的账号，不能当作已撤回")
}

func (s *Store) deleteGistRemote(ctx context.Context, apiBase, token, id string, pub Publication) error {
	resp, err := s.gistRequest(ctx, http.MethodDelete, apiBase, token, id, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return s.gistMissingIsWithdrawn(ctx, apiBase, token, pub)
	}
	detail := readErrorBody(resp)
	if detail == "" {
		detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return errors.New(detail)
}

func (s *Store) publishGist(ctx context.Context, a Artifact, n int, cfg PublishConfig, fileName string, htmlBytes []byte) (Publication, []string, error) {
	token, err := s.gistToken()
	if err != nil {
		return Publication{}, nil, err
	}
	apiBase := cfg.Gist.APIBaseURL
	if apiBase == "" {
		apiBase = defaultGistAPI
	}
	remoteName := fileName
	if cfg.Gist.FileName != "" {
		remoteName = cfg.Gist.FileName
	}
	public := cfg.Gist.Public
	newPub := Publication{
		Target:        TargetGist,
		RemoteName:    remoteName,
		Version:       n,
		PublishedAt:   s.now(),
		APIBaseURL:    apiBase,
		Public:        &public,
		GistTokenHash: gistTokenFingerprint(token),
	}
	if prev, ok := a.PublicationFor(TargetGist); ok {
		newPub.GistAccountID, newPub.GistAccount = prev.GistAccountID, prev.GistAccount
	}
	create := func() (Publication, error) {
		createBody, _ := json.Marshal(map[string]any{
			"description": a.Title,
			"public":      public,
			"files":       map[string]any{remoteName: map[string]string{"content": string(htmlBytes)}},
		})
		resp, err := s.gistRequest(ctx, http.MethodPost, apiBase, token, "", createBody)
		if err != nil {
			return Publication{}, &Error{Msg: "发布到 GitHub Gist 失败：" + err.Error()}
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			detail := readErrorBody(resp)
			if detail == "" {
				detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
			return Publication{}, &Error{Msg: "发布到 GitHub Gist 失败：" + detail}
		}
		var out gistResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return Publication{}, &Error{Msg: "GitHub Gist 返回了无法识别的响应"}
		}
		if out.ID == "" {
			return Publication{}, &Error{Msg: "GitHub Gist 没有返回 gist 编号"}
		}
		p := newPub
		p.RemoteID = out.ID
		p.URL = out.HTMLURL
		if out.Owner != nil {
			if out.Owner.ID != 0 {
				p.GistAccountID = out.Owner.ID
			}
			if out.Owner.Login != "" {
				p.GistAccount = out.Owner.Login
			}
		}
		if p.URL == "" {
			p.URL = "https://gist.github.com/" + out.ID
		}
		return p, nil
	}

	existing, hasExisting := a.PublicationFor(TargetGist)
	existingAPI := existing.APIBaseURL
	if existingAPI == "" {
		existingAPI = defaultGistAPI
	}
	if hasExisting && existing.RemoteID != "" && strings.TrimRight(existingAPI, "/") == strings.TrimRight(apiBase, "/") {
		// GitHub cannot change a gist's public flag through PATCH: a
		// visibility change creates a new gist and retracts the old one.
		if existing.Public == nil || *existing.Public != public {
			created, err := create()
			if err != nil {
				return Publication{}, nil, err
			}
			if err := s.deleteGistRemote(ctx, existingAPI, token, existing.RemoteID, existing); err != nil {
				if rerr := s.deleteGistRemote(ctx, apiBase, token, created.RemoteID, created); rerr != nil {
					return Publication{}, nil, &Error{Msg: fmt.Sprintf("切换 Gist 公开状态失败：旧 Gist 未能撤回（%v），新建的 Gist 也未能删除（%s，%v），请手动删除", err, created.URL, rerr)}
				}
				return Publication{}, nil, &Error{Msg: "切换 Gist 公开状态失败：旧 Gist 未能撤回：" + err.Error()}
			}
			return created, []string{existing.RemoteID}, nil
		}
		files := map[string]any{remoteName: map[string]string{"content": string(htmlBytes)}}
		if existing.RemoteName != "" && existing.RemoteName != remoteName {
			files[existing.RemoteName] = nil
		}
		patchBody, _ := json.Marshal(map[string]any{"description": a.Title, "files": files})
		resp, err := s.gistRequest(ctx, http.MethodPatch, apiBase, token, existing.RemoteID, patchBody)
		if err != nil {
			return Publication{}, nil, &Error{Msg: "发布到 GitHub Gist 失败：" + err.Error()}
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			if err := s.gistMissingIsWithdrawn(ctx, existingAPI, token, existing); err != nil {
				return Publication{}, nil, &Error{Msg: "发布到 GitHub Gist 失败：" + err.Error()}
			}
			created, err := create()
			if err != nil {
				return Publication{}, nil, err
			}
			return created, []string{existing.RemoteID}, nil
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			detail := readErrorBody(resp)
			if detail == "" {
				detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
			return Publication{}, nil, &Error{Msg: "发布到 GitHub Gist 失败：" + detail}
		}
		var out gistResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return Publication{}, nil, &Error{Msg: "GitHub Gist 返回了无法识别的响应"}
		}
		if out.ID == "" {
			out.ID = existing.RemoteID
		}
		p := newPub
		p.RemoteID = out.ID
		p.URL = out.HTMLURL
		if out.Owner != nil {
			if out.Owner.ID != 0 {
				p.GistAccountID = out.Owner.ID
			}
			if out.Owner.Login != "" {
				p.GistAccount = out.Owner.Login
			}
		}
		if p.URL == "" {
			p.URL = existing.URL
		}
		if p.URL == "" {
			p.URL = "https://gist.github.com/" + p.RemoteID
		}
		return p, []string{existing.RemoteID}, nil
	}
	created, err := create()
	if err != nil {
		return Publication{}, nil, err
	}
	return created, nil, nil
}

func (s *Store) retractS3(ctx context.Context, pub Publication) error {
	if pub.Endpoint == "" || pub.Bucket == "" || pub.RemoteID == "" {
		return errors.New("发布记录缺少 S3 地址，无法撤回")
	}
	accessKey := pub.AccessKeyID
	if accessKey == "" {
		cfg, _ := s.PublishConfig()
		accessKey = cfg.S3.AccessKeyID
	}
	if accessKey == "" {
		return errors.New("发布记录缺少 S3 Access Key，无法撤回")
	}
	secret, err := s.s3Secret()
	if err != nil {
		return err
	}
	region := pub.Region
	if region == "" {
		region = "us-east-1"
	}
	resp, err := s.s3Request(ctx, http.MethodDelete, s3ObjectURL(pub.Endpoint, pub.Bucket, pub.RemoteID), nil, "", accessKey, secret, region)
	if err != nil {
		return fmt.Errorf("S3 发布撤回失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		detail := readErrorBody(resp)
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("S3 发布撤回失败：%s", detail)
	}
	return nil
}

func (s *Store) retractGist(ctx context.Context, pub Publication) error {
	if pub.RemoteID == "" {
		return errors.New("发布记录缺少 Gist 编号，无法撤回")
	}
	token, err := s.gistToken()
	if err != nil {
		return err
	}
	apiBase := pub.APIBaseURL
	if apiBase == "" {
		apiBase = defaultGistAPI
	}
	if err := s.deleteGistRemote(ctx, apiBase, token, pub.RemoteID, pub); err != nil {
		return fmt.Errorf("GitHub Gist 发布撤回失败：%w", err)
	}
	return nil
}

// Retract removes every live published copy of the artifact for target. A
// remote copy that is already gone counts as retracted; copies that fail
// stay recorded so they can be retried.
func (s *Store) Retract(ctx context.Context, id, target string) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	return s.retractLocked(ctx, id, target)
}

func (s *Store) retractLocked(ctx context.Context, id, target string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if target == "" {
		target = TargetS3
	}
	if target != TargetS3 && target != TargetGist {
		return &Error{Msg: "不支持的发布目标"}
	}
	a, ok, err := s.Get(id)
	if err != nil {
		return err
	}
	if !ok {
		return &Error{Msg: "成果不存在"}
	}
	pubs := a.PublicationsFor(target)
	if len(pubs) == 0 {
		return &Error{Msg: "这个成果还没有发布到该目标"}
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	var deleted []Publication
	var errs []string
	for _, pub := range pubs {
		var derr error
		if target == TargetS3 {
			derr = s.retractS3(ctx, pub)
		} else {
			derr = s.retractGist(ctx, pub)
		}
		if derr != nil {
			errs = append(errs, derr.Error())
			continue
		}
		deleted = append(deleted, pub)
	}
	if len(deleted) > 0 {
		if _, uerr := s.updateArtifact(id, func(a *Artifact) error {
			removePublications(a, func(p Publication) bool {
				for _, d := range deleted {
					if samePublication(p, d) {
						return true
					}
				}
				return false
			})
			return nil
		}); uerr != nil {
			return uerr
		}
	}
	if len(errs) > 0 {
		return &Error{Msg: strings.Join(errs, "；")}
	}
	return nil
}

// RetractAll retracts every live copy of an artifact from all targets.
func (s *Store) RetractAll(ctx context.Context, id string) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	a, ok, err := s.Get(id)
	if err != nil {
		return err
	}
	if !ok {
		return &Error{Msg: "成果不存在"}
	}
	seen := map[string]bool{}
	var targets []string
	for _, p := range a.Publications {
		if !seen[p.Target] {
			seen[p.Target] = true
			targets = append(targets, p.Target)
		}
	}
	var errs []string
	for _, target := range targets {
		if err := s.retractLocked(ctx, id, target); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return &Error{Msg: strings.Join(errs, "；")}
	}
	return nil
}
