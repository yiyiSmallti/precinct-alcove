package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A pull request may live in another repository than origin: the one origin
// was forked from. It is reached on origin's own server and with the access
// the user has there, never on a server only a link names.

// source is the repository a branch was pushed to, as each forge names the
// head of a pull request that comes from a fork.
type source struct {
	full string // owner/name
	id   string // GitLab's project id, Azure's repository id
}

func (p *PR) review(who Person) {
	p.Reviewers = append(p.Reviewers, who.Name)
	p.People = append(p.People, who)
}

// splitLink takes a pull request's link apart: the repository's page and
// the number.
func splitLink(link string) (string, int) {
	link, _, _ = strings.Cut(strings.TrimSpace(link), "#")
	link, _, _ = strings.Cut(link, "?")
	all := pullNumber.FindAllStringIndex(link, -1)
	if all == nil {
		return "", 0
	}
	at := all[len(all)-1]
	return strings.TrimSuffix(link[:at[0]], "/-"), NumberOf(link[at[0]:])
}

var errElsewhere = errors.New("关联请求不在 origin 所在的平台上，请重新关联")

// verified are the public addresses a Gitea server gave its own pull
// requests, by API address: ROOT_URL need not be where origin points.
var verified sync.Map

// at is the client of the repository link's pull request is in.
func (c *client) at(ctx context.Context, link string, o Options) (*client, error) {
	web, n := splitLink(link)
	if n == 0 {
		return nil, fmt.Errorf("%s 不是 PR 的链接", link)
	}
	if strings.EqualFold(web, c.Web) {
		return c, nil
	}
	u, err := url.Parse(web)
	if err != nil || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errElsewhere
	}
	if c.Provider != Gitea {
		if !strings.EqualFold(u.Host, strings.TrimPrefix(strings.TrimPrefix(c.root, "https://"), "http://")) && c.Provider != "azure" {
			return nil, errElsewhere
		}
		return c.sibling(ctx, web, o)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return nil, errElsewhere
	}
	full := strings.Join(parts[len(parts)-2:], "/")
	d, err := c.sibling(ctx, full, o)
	if err != nil {
		return nil, err
	}
	// A link at another address is this server's only if the server itself
	// gives the pull request that address.
	base := strings.ToLower(web[:strings.LastIndex(web[:strings.LastIndex(web, "/")], "/")])
	if base == strings.ToLower(c.base) || base == strings.ToLower(strings.TrimSuffix(c.g.api, "/api/v1")) {
		return d, nil
	}
	key := c.g.api + "\n" + base
	if _, ok := verified.Load(key); !ok {
		var p giteaPull
		if err := d.get(ctx, d.pull(n), &p); err != nil {
			return nil, err
		}
		if got, _ := splitLink(p.HTMLURL); !strings.EqualFold(got, web) {
			return nil, errElsewhere
		}
		verified.Store(key, true)
	}
	return d, nil
}

// sibling is the client of another repository on origin's server: web is its
// page, or owner/name on a Gitea.
func (c *client) sibling(ctx context.Context, web string, o Options) (*client, error) {
	if c.Provider == Gitea {
		web = c.base + "/" + web
	}
	if strings.EqualFold(web, c.Web) {
		return c, nil
	}
	if u, err := url.Parse(web); err == nil && c.Provider == "gitlab" {
		// On the address origin uses: a link does not turn https into http.
		web = c.root + u.EscapedPath()
	}
	r, err := parseRemote(web)
	if err != nil {
		return nil, errElsewhere
	}
	own := false
	repo, a, err := identify(r, Options{Credentials: func(web string) (Access, error) {
		if o.Credentials != nil {
			if a, err := o.Credentials(web); err != nil || a.Token != "" {
				own = true
				return a, err
			}
		}
		a := c.access
		a.Provider = c.Provider
		return a, nil
	}})
	if err != nil {
		return nil, err
	}
	if repo.Provider != c.Provider {
		return nil, errElsewhere
	}
	repo.Branch, repo.Base = c.Branch, c.Base
	d := *c
	d.Repository, d.access = repo, a
	if c.g != nil {
		g := *c.g
		g.owner, g.name = r.owner, r.name
		if own {
			g.token = a.Token
		} else if g.token == "" {
			// A helper may hold a credential for each path.
			if user, pass := credential(ctx, c.dir, r); pass != "" {
				g.user, g.pass = user, pass
			}
		}
		d.g = &g
		d.api = g.api + g.repoPath()
	}
	if own && c.Provider == "github" {
		d.env = append(append([]string(nil), c.env...), "GH_TOKEN="+a.Token)
	}
	return &d, nil
}

// read is the pull request at known, or the one of the branch that was
// pushed to from (nil: to this repository itself).
func (c *client) read(ctx context.Context, branch, known string, from *source) (*PR, error) {
	switch c.Provider {
	case "github":
		if from != nil {
			owner, _, _ := strings.Cut(from.full, "/")
			branch = owner + ":" + branch
		}
		return c.githubLookup(ctx, branch, known)
	case Gitea:
		full := c.g.owner + "/" + c.g.name
		if from != nil {
			full = from.full
		}
		return c.g.lookup(ctx, branch, known, full)
	}
	return c.lookup(ctx, branch, NumberOf(known), from)
}

// byBranch is the pull request of origin's branch: one in origin itself, or
// else one it sent to the repository it was forked from.
func (c *client) byBranch(ctx context.Context, branch string, o Options) (*PR, error) {
	p, own := c.read(ctx, branch, "", nil)
	// A fork may have its own requests turned off: what it sent on counts.
	if own != nil && !refused(own) || p != nil || c.Provider == "github" && c.gh == "" {
		return p, own
	}
	up, err := c.upstream(ctx, o)
	if err != nil || up.web == "" {
		return nil, first(own, err)
	}
	d, err := c.sibling(ctx, up.web, o)
	if err != nil || d == c {
		return nil, first(own, err)
	}
	if p, err = d.read(ctx, branch, "", &up.from); p == nil {
		return nil, first(own, err)
	}
	return p, err
}

type upstream struct {
	web  string // "" when origin is no fork
	from source // origin, as the head of a pull request there
	at   time.Time
}

// upstreams remembers what origin was forked from, by its page.
var upstreams sync.Map

func (c *client) upstream(ctx context.Context, o Options) (upstream, error) {
	if v, ok := upstreams.Load(c.Web); ok && time.Since(v.(upstream).at) < probeTTL {
		return v.(upstream), nil
	}
	type repository struct {
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
	}
	var v struct {
		ID     any
		Full   string `json:"full_name"`
		Path   string `json:"path_with_namespace"`
		Parent *repository
		Forked *struct {
			Path string `json:"path_with_namespace"`
		} `json:"forked_from_project"`
		ParentRepository *struct {
			Name    string
			Project struct{ Name string }
		}
	}
	path := ""
	if c.Provider == "azure" {
		path = "?includeParent=true"
	}
	if err := c.get(ctx, path, &v); err != nil {
		// Not allowed to see the repository itself: nothing is known of a
		// fork, and the branch has no request here.
		if refused(err) {
			return upstream{}, nil
		}
		return upstream{}, err
	}
	up := upstream{from: source{full: first(v.Full, v.Path), id: idOf(v.ID)}, at: time.Now()}
	switch {
	case v.Parent != nil && v.Parent.FullName != "":
		up.web = v.Parent.FullName
		if c.Provider != Gitea {
			up.web = c.root + "/" + up.web
		}
	case v.Forked != nil && v.Forked.Path != "":
		up.web = c.root + "/" + v.Forked.Path
	case v.ParentRepository != nil && v.ParentRepository.Name != "":
		up.web = c.root + "/" + c.organization() + "/" + url.PathEscape(v.ParentRepository.Project.Name) + "/_git/" + url.PathEscape(v.ParentRepository.Name)
	}
	upstreams.Store(c.Web, up)
	return up, nil
}

// idOf is an id as text: a number on one forge, a GUID on another.
func idOf(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%.0f", v)
	}
	return ""
}

// statusError is an answer that refused a request.
type statusError struct {
	provider, message string
	status            int
	text              string // the whole of what to say, when set
}

func (e *statusError) Error() string {
	if e.text != "" {
		return e.text
	}
	if e.message != "" {
		return fmt.Sprintf("%s 请求失败（HTTP %d）：%s", ProviderName(e.provider), e.status, e.message)
	}
	return fmt.Sprintf("%s 请求失败（HTTP %d），请检查令牌、权限及分支状态", ProviderName(e.provider), e.status)
}

// refused reports that a server answered that there is no such thing, or
// none this user may see; a server that could not be reached has not.
func refused(err error) bool {
	var e *statusError
	if errors.As(err, &e) {
		return e.status == 401 || e.status == 403 || missing(err)
	}
	return err != nil && (strings.Contains(err.Error(), "(HTTP 404)") || strings.Contains(err.Error(), "(HTTP 403)"))
}

func missing(err error) bool {
	var e *statusError
	return errors.As(err, &e) && (e.status == 404 || e.status == 405)
}

// following is the HTTP client for a request that may be redirected: the
// user's credential goes only where trusts says, and never from https to
// http. Only reads follow a redirect.
func following(trusts func(*url.URL) bool) *http.Client {
	local := *httpClient
	local.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		last := via[len(via)-1]
		if next.Method != http.MethodGet || via[0].Method != http.MethodGet || len(via) > 5 || next.URL.User != nil ||
			last.URL.Scheme == "https" && next.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		if !trusts(next.URL) {
			next.Header.Del("Authorization")
		}
		return nil
	}
	return &local
}

// trusts reports an address of the Gitea server itself, on whatever port or
// scheme.
func (g *gitea) trusts(u *url.URL) bool {
	api, err := url.Parse(g.api)
	return err == nil && strings.EqualFold(api.Hostname(), u.Hostname())
}

// absolute is link as an address of its own: a server may give a path on
// itself.
func absolute(page, link string) string {
	base, err := url.Parse(page)
	if err != nil || !strings.HasPrefix(link, "/") {
		return link
	}
	u, err := base.Parse(link)
	if err != nil {
		return link
	}
	return u.String()
}
