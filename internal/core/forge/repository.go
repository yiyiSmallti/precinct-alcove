package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Repository has no credentials, even for an origin with userinfo.
type Repository struct {
	Provider, Web, Branch, Base string
	api, project, collection    string
	// root is the server the repository's page is on; base also has the
	// path a Gitea is served under.
	root, base string
}
type Access struct{ Provider, User, Token string }

func originOf(ctx context.Context, dir string) (remote, error) {
	raw, err := git(ctx, dir, "remote", "get-url", "origin")
	if err == nil {
		if r, e := parseRemote(raw); e == nil {
			return r, nil
		}
	}
	return remote{}, errors.New("找不到可用的 origin 仓库")
}

func Identify(ctx context.Context, dir string, o Options) (Repository, error) {
	r, err := originOf(ctx, dir)
	if err != nil {
		return Repository{}, err
	}
	repo, _, err := identify(r, o)
	if err != nil {
		return Repository{}, err
	}
	repo.Branch, _ = git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	base, _ := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	repo.Base = strings.TrimPrefix(base, "origin/")
	return repo, nil
}

func identify(r remote, o Options) (Repository, Access, error) {
	var repo Repository
	var a Access
	host := strings.ToLower(r.host)
	path := strings.TrimSuffix(strings.Trim(r.path, "/"), ".git")
	if r.ssh && strings.Contains(path, "%") {
		if v, e := url.PathUnescape(path); e == nil {
			path = v
		}
	}
	parts := strings.Split(path, "/")
	invalid := errors.New("origin 地址无效或不受支持")
	if (r.scheme != "https" && r.scheme != "http") || strings.ContainsAny(host+path, "\r\n\\\x00") {
		return repo, a, invalid
	}
	for i, v := range parts {
		if v == "" || v == "." || v == ".." {
			return repo, a, invalid
		}
		parts[i] = url.PathEscape(v)
	}
	slug := strings.Join(parts, "/")
	root := r.scheme + "://" + host
	repo.Web, repo.root, repo.base = root+"/"+slug, root, r.base
	repo.collection = "/pulls"
	switch {
	case host == "github.com":
		if len(parts) != 2 {
			return repo, a, invalid
		}
		repo.Provider = "github"
		repo.root = "https://github.com"
		repo.Web = repo.root + "/" + slug
		repo.api = "repos/" + slug
	case host == "bitbucket.org":
		if len(parts) != 2 {
			return repo, a, invalid
		}
		repo.Provider = "bitbucket"
		repo.root = "https://bitbucket.org"
		repo.Web = repo.root + "/" + slug
		repo.api = "https://api.bitbucket.org/2.0/repositories/" + slug
		repo.collection = "/pullrequests"
	case host == "dev.azure.com" || host == "ssh.dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com"):
		if strings.HasSuffix(host, ".visualstudio.com") && host != "vs-ssh.visualstudio.com" {
			parts = append([]string{strings.TrimSuffix(host, ".visualstudio.com")}, parts...)
		}
		if len(parts) == 4 && parts[0] == "v3" {
			parts = []string{parts[1], parts[2], "_git", parts[3]}
		}
		if len(parts) == 3 && parts[1] == "_git" {
			parts = []string{parts[0], parts[2], "_git", parts[2]}
		}
		if len(parts) != 4 || parts[2] != "_git" {
			return repo, a, invalid
		}
		repo.Provider = "azure"
		repo.root = "https://dev.azure.com"
		repo.project = repo.root + "/" + parts[0] + "/" + parts[1]
		repo.Web = repo.project + "/_git/" + parts[3]
		repo.api = repo.project + "/_apis/git/repositories/" + parts[3]
		repo.collection = "/pullrequests"
	case host == "gitlab.com" || strings.HasPrefix(host, "gitlab."):
		repo.Provider = "gitlab"
	default:
		repo.Provider = "gitea"
	}
	if o.Credentials != nil {
		var err error
		a, err = o.Credentials(repo.Web)
		if err != nil {
			return repo, a, err
		}
		if (repo.Provider == Gitea || repo.Provider == "gitlab" && host != "gitlab.com") && (a.Provider == "gitlab" || a.Provider == Gitea) {
			repo.Provider = a.Provider
		}
		if a.Provider != "" && a.Provider != repo.Provider {
			return repo, a, invalid
		}
		if a.Token != "" && !strings.HasPrefix(repo.Web, "https://") {
			return repo, a, errors.New("令牌仅可用于 HTTPS 仓库")
		}
	}
	switch repo.Provider {
	case "gitlab":
		repo.api = root + "/api/v4/projects/" + url.PathEscape(path)
		repo.collection = "/merge_requests"
	case "gitea":
		repo.api = r.base + "/api/v1/repos/" + parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return repo, a, nil
}

func (r Repository) Link(n int) string {
	suffix := map[string]string{"github": "pull", "gitea": "pulls", "gitlab": "-/merge_requests", "azure": "pullrequest", "bitbucket": "pull-requests"}
	return fmt.Sprintf("%s/%s/%d", r.Web, suffix[r.Provider], n)
}

type client struct {
	Repository
	access  Access
	g       *gitea
	gh, dir string
	env     []string
}

func connect(ctx context.Context, dir string, r remote, o Options) (*client, error) {
	repo, a, err := identify(r, o)
	if err != nil {
		return nil, err
	}
	c := &client{Repository: repo, access: a, dir: dir}
	switch repo.Provider {
	case "gitea":
		if a.Token != "" {
			c.g = &gitea{api: r.base + "/api/v1", host: r.host, owner: r.owner, name: r.name, token: a.Token}
			c.api = c.g.api + c.g.repoPath()
		} else {
			g, e := giteaFor(ctx, dir, r)
			if e != nil || g == nil {
				return nil, e
			}
			c.g = g
			c.api = g.api + g.repoPath()
		}
	case "github":
		if o.GitHubCLI != nil {
			c.gh, c.env = o.GitHubCLI(ctx)
		}
		if a.Token != "" {
			c.env = append(c.env, "GH_TOKEN="+a.Token)
		}
	}
	return c, nil
}

// organization is the Azure organization the repository is in.
func (c *client) organization() string {
	org, _, _ := strings.Cut(strings.TrimPrefix(c.project, c.root+"/"), "/")
	return org
}

type fields = map[string]any

func (c *client) pull(n int) string { return c.collection + "/" + strconv.Itoa(n) }
func (c *client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, "GET", path, nil, out)
}

// call asks the forge's API for path: one in the repository, or a whole
// address on the same service that c itself made.
func (c *client) call(ctx context.Context, method, path string, data fields, out any) error {
	var input []byte
	var err error
	if data != nil {
		input, err = json.Marshal(data)
		if err != nil {
			return err
		}
	}
	var raw []byte
	if c.Provider == "github" {
		if c.gh == "" {
			return errNoCLI
		}
		target := c.api + path
		if path == "graphql" {
			target = path
		}
		args := []string{"api", "--hostname", "github.com", "-X", method, target}
		if data != nil {
			args = append(args, "--input", "-")
		}
		v, e := runGHInput(ctx, c.gh, c.env, c.dir, string(input), args...)
		if e != nil {
			return e
		}
		raw = []byte(v)
	} else {
		endpoint := c.api + path
		if path != "" && path[0] != '/' && path[0] != '?' && path[0] != '.' {
			endpoint = path
		}
		preview := ""
	again:
		target := endpoint
		if c.Provider == "azure" {
			sep := "?"
			if strings.Contains(target, "?") {
				sep = "&"
			}
			target += sep + "api-version=7.1" + preview
		}
		req, e := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(input))
		if e != nil {
			return e
		}
		if _, text := out.(*string); text {
			req.Header.Set("Accept", "text/plain, */*;q=0.5")
		} else {
			req.Header.Set("Accept", "application/json")
		}
		if data != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		switch {
		case c.Provider == "gitea" && c.access.Token != "":
			req.Header.Set("Authorization", "token "+c.access.Token)
		case c.Provider == "gitea" && c.g != nil && c.g.pass != "":
			req.SetBasicAuth(c.g.user, c.g.pass)
		case c.access.Token == "":
			if c.Provider == "azure" || method != "GET" {
				return errors.New("请先在工作台填写访问令牌")
			}
		case c.Provider == "azure" || c.Provider == "bitbucket" && c.access.User != "":
			req.SetBasicAuth(c.access.User, c.access.Token)
		default:
			req.Header.Set("Authorization", "Bearer "+c.access.Token)
		}
		transport := httpClient
		// Bitbucket serves diffs through a redirect within its API, and the
		// log of a finished step from a storage that gets no token of ours.
		// Any service may keep its logs in such a storage.
		if c.Provider == "bitbucket" || strings.HasSuffix(path, "/log") || strings.HasSuffix(path, "/logs") || strings.HasSuffix(path, "/trace") {
			transport = following(func(u *url.URL) bool { return strings.HasPrefix(u.String(), c.api+"/") })
		}
		if c.Provider == Gitea && c.g != nil {
			transport = following(c.g.trusts)
		}
		resp, e := transport.Do(req)
		if e != nil {
			return fmt.Errorf("连不上 %s：%w", ProviderName(c.Provider), e)
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			// Azure refuses a resource still in preview unless the version
			// says so; nothing was done yet, so any request may be repeated.
			if c.Provider == "azure" && resp.StatusCode == 400 && preview == "" && bytes.Contains(body, []byte("VssInvalidPreviewVersionException")) {
				preview = "-preview"
				goto again
			}
			return &statusError{provider: c.Provider, status: resp.StatusCode, message: refusal(body)}
		}
		if out == nil {
			return nil
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return err
		}
	}
	if out == nil {
		return nil
	}
	if str, ok := out.(*string); ok {
		*str = string(raw)
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s 返回数据无效：%w", c.Provider, err)
	}
	return nil
}

// refusal is the reason in a refused request's answer, "" when it gives none.
func refusal(body []byte) string {
	var v struct {
		Message json.RawMessage
		Error   json.RawMessage
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{v.Message, v.Error} {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			var nested struct{ Message string }
			if json.Unmarshal(raw, &nested); nested.Message != "" {
				s = nested.Message
			} else {
				s = string(raw) // GitLab names each field that is wrong
			}
		}
		if s = strings.TrimSpace(s); s != "" && s != "null" {
			r := []rune(s)
			return string(r[:min(len(r), 300)])
		}
	}
	return ""
}

// Gitea is also the initial selection on an unrecognized self-hosted origin.
const Gitea = "gitea"

func ProviderName(id string) string {
	return map[string]string{"github": "GitHub", Gitea: "Gitea", "gitlab": "GitLab", "bitbucket": "Bitbucket", "azure": "Azure DevOps"}[id]
}
