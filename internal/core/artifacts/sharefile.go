package artifacts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
)

// Other things than artifacts go out through the same target and
// credentials: a single file, published, replaced in place (its link stays
// the same) and taken back. The caller keeps the Publication.

const (
	fileTimeout = 5 * time.Minute
	// maxGistFile is the most the Gist API serves of one file.
	maxGistFile = 10 << 20
)

// FileUpload is one file to publish.
type FileUpload struct {
	Title       string // the Gist's description
	Folder      string // the folder under the configured S3 prefix
	Name        string
	ContentType string
	Data        []byte
	// Page is a page for people to read, put next to the file: in the
	// same folder, where the link then points, or in the same Gist.
	Page *FilePage
}

// FilePage is the page next to a published file.
type FilePage struct {
	Name, ContentType string
	Data              []byte
}

// pageKey is where the page of an S3 file is.
func pageKey(pub Publication) string { return path.Join(path.Dir(pub.RemoteID), pub.PageName) }

// filePublication is where cfg publishes to, the object still to be named.
func filePublication(cfg PublishConfig) Publication {
	if cfg.Target == TargetS3 {
		return Publication{Target: TargetS3, Endpoint: cfg.S3.Endpoint, Bucket: cfg.S3.Bucket, Region: cfg.S3.Region, AccessKeyID: cfg.S3.AccessKeyID}
	}
	api := cfg.Gist.APIBaseURL
	if api == "" {
		api = defaultGistAPI
	}
	public := cfg.Gist.Public
	return Publication{Target: TargetGist, APIBaseURL: api, Public: &public}
}

// reach is pub with the credentials saved now, or why they are not for it: a
// key is never offered to a place other than the one it was saved for.
func (s *Store) reach(pub Publication) (Publication, error) {
	cfg, err := s.PublishConfig()
	if err != nil {
		return pub, err
	}
	switch pub.Target {
	case TargetS3:
		if cfg.S3.Endpoint != pub.Endpoint || cfg.S3.Bucket != pub.Bucket {
			return pub, &Error{Msg: "发布设置里的 S3 存储已经换了，请先换回分享时用的存储"}
		}
		pub.Region, pub.AccessKeyID = cfg.S3.Region, cfg.S3.AccessKeyID
	case TargetGist:
		api := cfg.Gist.APIBaseURL
		if api == "" {
			api = defaultGistAPI
		}
		if api != pub.APIBaseURL {
			return pub, &Error{Msg: "发布设置里的 Gist 地址已经换了，请先换回分享时用的地址"}
		}
	default:
		return pub, &Error{Msg: "不支持的发布目标"}
	}
	return pub, nil
}

// PublishFile uploads a file to the configured target, which must still be
// expected: what the user confirmed. With prev it replaces that copy where it
// is, whatever the target is now.
func (s *Store) PublishFile(ctx context.Context, f FileUpload, expected PublishConfig, prev *Publication) (Publication, error) {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	var pub Publication
	var err error
	if prev != nil {
		if pub, err = s.reach(*prev); err != nil {
			return Publication{}, err
		}
	} else {
		cfg, err := s.PublishConfig()
		if err != nil {
			return Publication{}, err
		}
		if cfg.Target != TargetS3 && cfg.Target != TargetGist {
			return Publication{}, &Error{Msg: "还没有配置发布目标"}
		}
		if cfg != expected {
			return Publication{}, &Error{Msg: "发布设置已变化，请重新确认发布目标"}
		}
		pub = filePublication(cfg)
		if pub.Target == TargetS3 {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return Publication{}, err
			}
			pub.RemoteID = joinS3Key(cfg.S3.Prefix, f.Folder, hex.EncodeToString(id[:]), f.Name)
			pub.URL = s3PublicURL(cfg.S3, pub.RemoteID)
			if f.Page != nil {
				pub.PageName = f.Page.Name
				pub.URL = s3PublicURL(cfg.S3, pageKey(pub))
			}
			if !strings.HasPrefix(pub.URL, "https://") {
				return Publication{}, &Error{Msg: "存储的公开地址不是 https://，别人打不开。请在发布设置里填写 https 的公开访问地址"}
			}
		}
	}
	pub.RemoteName, pub.PublishedAt = f.Name, s.now()
	pub.Version++
	ctx, cancel := context.WithTimeout(ctx, fileTimeout)
	defer cancel()
	if pub.Target == TargetS3 {
		err = s.putS3File(ctx, pub, pub.RemoteID, f.ContentType, f.Data)
		// An older copy without a page keeps its link: no page is added.
		if err == nil && f.Page != nil && pub.PageName != "" {
			err = s.putS3File(ctx, pub, pageKey(pub), f.Page.ContentType, f.Page.Data)
		}
		if err != nil && prev == nil {
			// The upload may have arrived although the answer did not.
			clean, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			if pub.PageName != "" {
				page := pub
				page.RemoteID = pageKey(pub)
				_ = s.retractS3(clean, page)
			}
			_ = s.retractS3(clean, pub)
			stop()
		}
		return pub, err
	}
	return s.putGistFile(ctx, pub, f)
}

func answerError(resp *http.Response) error {
	if detail := readErrorBody(resp); detail != "" {
		return errors.New(detail)
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}

func (s *Store) putS3File(ctx context.Context, pub Publication, key, contentType string, data []byte) error {
	secret, err := s.s3Secret()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s3ObjectURL(pub.Endpoint, pub.Bucket, key), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	// The same link is written again by an update.
	req.Header.Set("Cache-Control", "no-cache")
	signS3V4(req, data, pub.AccessKeyID, secret, pub.Region, s.now())
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("发布到 S3 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("发布到 S3 失败：%w", answerError(resp))
	}
	return nil
}

func (s *Store) putGistFile(ctx context.Context, pub Publication, f FileUpload) (Publication, error) {
	if len(f.Data) > maxGistFile {
		return Publication{}, &Error{Msg: "内容超过 10 MB，Gist 放不下，请少选几个技能或改用 S3 存储"}
	}
	token, err := s.gistToken()
	if err != nil {
		return Publication{}, err
	}
	files := map[string]any{f.Name: map[string]string{"content": string(f.Data)}}
	if f.Page != nil {
		files[f.Page.Name] = map[string]string{"content": string(f.Page.Data)}
		pub.PageName = f.Page.Name
	}
	body := map[string]any{"description": f.Title, "files": files}
	method := http.MethodPatch
	if pub.RemoteID == "" {
		method = http.MethodPost
		body["public"] = pub.Public != nil && *pub.Public
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Publication{}, err
	}
	resp, err := s.gistRequest(ctx, method, pub.APIBaseURL, token, pub.RemoteID, raw)
	if err != nil {
		return Publication{}, fmt.Errorf("发布到 GitHub Gist 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && pub.RemoteID != "" {
		return Publication{}, &Error{Msg: "找不到原来的 Gist，它可能已被删除，或者 GitHub 账号换了。可以重新分享一次"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Publication{}, fmt.Errorf("发布到 GitHub Gist 失败：%w", answerError(resp))
	}
	var out gistResponse
	// The answer repeats the file.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*maxGistFile)).Decode(&out); err != nil || out.ID == "" {
		if pub.RemoteID == "" {
			return Publication{}, &Error{Msg: "GitHub Gist 返回了无法识别的响应"}
		}
		out.ID = pub.RemoteID
	}
	pub.RemoteID = out.ID
	if out.HTMLURL != "" {
		pub.URL = out.HTMLURL
	}
	if pub.URL == "" {
		pub.URL = "https://gist.github.com/" + out.ID
	}
	if out.Owner != nil {
		pub.GistAccountID, pub.GistAccount = out.Owner.ID, out.Owner.Login
	}
	pub.GistTokenHash = gistTokenFingerprint(token)
	return pub, nil
}

// RetractFile deletes a published file. One already gone counts as done.
func (s *Store) RetractFile(ctx context.Context, pub Publication) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	pub, err := s.reach(pub)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if pub.Target == TargetS3 {
		return s.retractS3File(ctx, pub)
	}
	return s.retractGist(ctx, pub)
}

// retractS3File deletes the file and its page, the page first: a page left
// behind would point at nothing.
func (s *Store) retractS3File(ctx context.Context, pub Publication) error {
	if pub.PageName != "" {
		page := pub
		page.RemoteID = pageKey(pub)
		if err := s.retractS3(ctx, page); err != nil {
			return err
		}
	}
	return s.retractS3(ctx, pub)
}

// PublicFile reports whether a published file can be read without the
// user's credentials, as the people given its link will.
func (s *Store) PublicFile(ctx context.Context, pub Publication) bool {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pub.URL, nil)
	if err != nil {
		return false
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
