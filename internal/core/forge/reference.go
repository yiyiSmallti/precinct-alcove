package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Reference struct {
	URL, Title, Body, Head string
}

var linkPattern = regexp.MustCompile(`https?://[^\s<>?#]+/(?:pulls?|issues)/[1-9][0-9]*\b`)
var commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func ReferenceLink(text string) string {
	return linkPattern.FindString(text)
}

type Source struct {
	Link, API    string
	number       int
	pull, github bool
}

// Only the configured origin determines where a credential can go. Never
// follow a URL supplied by a pull request, including its fork clone URL.
func ResolveSource(ctx context.Context, dir, link string) (Source, error) {
	origin, err := git(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return Source{}, errors.New("当前仓库没有 origin 远端")
	}
	r, err := parseRemote(origin)
	if err != nil || r.scheme != "https" && r.scheme != "http" {
		return Source{}, errors.New("无法识别仓库远端")
	}
	return resolveSource(r, link)
}

func resolveSource(r remote, link string) (Source, error) {
	u, err := url.Parse(link)
	if err != nil || u.User != nil {
		return Source{}, errors.New("链接格式无效")
	}
	path := strings.TrimRight(u.Path, "/")
	pos := strings.LastIndexByte(path, '/')
	if pos < 1 {
		return Source{}, errors.New("缺少编号")
	}
	n, err := strconv.Atoi(path[pos+1:])
	if err != nil || n < 1 {
		return Source{}, errors.New("编号无效")
	}
	path = path[:pos]
	pos = strings.LastIndexByte(path, '/')
	if pos < 1 {
		return Source{}, errors.New("缺少仓库名")
	}
	kind := path[pos+1:]
	base := u.Scheme + "://" + u.Host + path[:pos]
	if !strings.EqualFold(base, r.base+"/"+r.owner+"/"+r.name) {
		return Source{}, errors.New("请使用当前仓库的 PR 或 Issue 链接")
	}
	src := Source{Link: link, number: n, github: strings.EqualFold(r.host, "github.com")}
	switch kind {
	case "pull", "pulls":
		src.pull = true
	case "issues":
	default:
		return Source{}, errors.New("请使用 PR 或 Issue 链接")
	}
	api := r.base + "/api/v1"
	if src.github {
		api = "https://api.github.com"
	}
	src.API = api + "/repos/" + url.PathEscape(r.owner) + "/" + url.PathEscape(r.name)
	return src, nil
}

func (s Source) Read(ctx context.Context, dir, token string) (Reference, error) {
	kind := "issues"
	if s.pull {
		kind = "pulls"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/%s/%d", s.API, kind, s.number), nil)
	if err != nil {
		return Reference{}, err
	}
	if token != "" {
		if req.URL.Scheme != "https" && req.URL.Hostname() != "127.0.0.1" && req.URL.Hostname() != "localhost" && req.URL.Hostname() != "::1" {
			return Reference{}, errors.New("请通过 HTTPS 使用访问令牌")
		}
		scheme := "token "
		if s.github {
			scheme = "Bearer "
		}
		req.Header.Set("Authorization", scheme+token)
	}
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Reference{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Reference{}, fmt.Errorf("读取链接失败（HTTP %d），请检查仓库和访问令牌", resp.StatusCode)
	}
	var data struct {
		Title, Body string
		Head        struct{ SHA string }
		Pull        *struct{} `json:"pull_request"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data); err != nil {
		return Reference{}, errors.New("无法读取链接内容")
	}
	if !s.pull && data.Pull != nil {
		s.pull = true
		return s.Read(ctx, dir, token)
	}
	ref := Reference{URL: s.Link, Title: data.Title, Body: data.Body, Head: data.Head.SHA}
	if strings.TrimSpace(ref.Title) == "" {
		return Reference{}, errors.New("链接没有标题")
	}
	if s.pull || ref.Head != "" {
		if !commitPattern.MatchString(ref.Head) {
			return Reference{}, errors.New("链接没有有效的提交编号")
		}
		if err := ensureHead(ctx, dir, s.number, ref.Head); err != nil {
			return Reference{}, err
		}
	}
	return ref, nil
}

func ensureHead(ctx context.Context, dir string, n int, sha string) error {
	have := func() bool { _, err := git(ctx, dir, "cat-file", "-e", sha+"^{commit}"); return err == nil }
	if have() {
		return nil
	}
	// No local branch changes, tags, or updates to a concurrent FETCH_HEAD.
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "origin", fmt.Sprintf("refs/pull/%d/head", n))
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if cmd.Run() != nil || !have() {
		return errors.New("无法取得该 PR 的提交，请检查 Git 远端权限或重新读取链接")
	}
	return nil
}
