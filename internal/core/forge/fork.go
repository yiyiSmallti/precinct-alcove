package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Target is a repository a pull request from origin can go to: origin
// itself, or one it was forked from. Base is its default branch.
type Target struct{ Web, Name, Base string }

// networkMax bounds how far up a fork of a fork is followed.
const networkMax = 3

func (c *client) name() string {
	root := c.root
	if c.Provider == Gitea {
		root = c.Repository.base
	}
	name := strings.TrimPrefix(c.Web, root+"/")
	if v, err := url.PathUnescape(name); err == nil {
		name = v
	}
	return strings.Replace(name, "/_git/", "/", 1)
}

func (c *client) target(ctx context.Context) (Target, error) {
	var v struct {
		Default       string `json:"default_branch"` // GitHub, GitLab, Gitea
		DefaultBranch string // Azure
		Mainbranch    struct{ Name string }
	}
	err := c.get(ctx, "", &v)
	return Target{Web: c.Web, Name: c.name(), Base: first(v.Default, strings.TrimPrefix(v.DefaultBranch, "refs/heads/"), v.Mainbranch.Name)}, err
}

// network is origin and the repositories above it, nearest first. GitHub and
// GitLab take a request to any of them, the others only to the parent.
func (c *client) network(ctx context.Context, o Options) ([]*client, error) {
	out := []*client{c}
	for at := c; len(out) <= networkMax; {
		up, err := at.upstream(ctx, o)
		if err != nil || up.web == "" {
			return out, err
		}
		d, err := at.sibling(ctx, up.web, o)
		if err != nil || slices.ContainsFunc(out, func(x *client) bool { return strings.EqualFold(x.Web, d.Web) }) {
			return out, err
		}
		out = append(out, d)
		if c.Provider != "github" && c.Provider != "gitlab" {
			break
		}
		at = d
	}
	return out, nil
}

// targets lists where a new request can go.
func (c *client) targets(ctx context.Context, o Options) (Result, error) {
	var out Result
	all, err := c.network(ctx, o)
	if err != nil {
		out.Note = "没能读全上游仓库：" + err.Error()
	}
	for i, d := range all {
		t, err := d.target(ctx)
		if err != nil {
			if i == 0 {
				return out, err
			}
			out.Note = "没能读取上游仓库 " + d.name() + "：" + err.Error()
			continue
		}
		out.Targets = append(out.Targets, t)
	}
	return out, nil
}

// toward is the client of the repository a new request goes to, and where
// its branch comes from: nil when that is the same repository. Only origin
// and the repositories it was forked from are taken.
func (c *client) toward(ctx context.Context, o Options, web string) (*client, *source, error) {
	if web == "" || strings.EqualFold(web, c.Web) {
		return c, nil, nil
	}
	all, err := c.network(ctx, o)
	for _, d := range all[1:] {
		if strings.EqualFold(d.Web, web) {
			up, err := c.upstream(ctx, o)
			return d, &up.from, err
		}
	}
	return nil, nil, first(err, errors.New("目标仓库不是 origin 的上游，请重新选择"))
}

// branches are the names of the repository's branches.
func (c *client) branches(ctx context.Context) (Result, error) {
	var out Result
	type ref struct{ Name string }
	var list []ref
	whole := true
	var err error
	switch c.Provider {
	case "azure":
		var page struct{ Value []ref }
		err = c.get(ctx, "/refs?filter=heads/&$top=1000", &page)
		list, whole = page.Value, len(page.Value) < 1000
	case Gitea:
		// A page may be shorter than asked for: the server has its own cap.
		for page := 1; ; page++ {
			var one []ref
			if err = c.get(ctx, fmt.Sprintf("/branches?limit=50&page=%d", page), &one); err != nil || len(one) == 0 {
				break
			}
			list = append(list, one...)
			if page == 2*pagesMax {
				whole = false
				break
			}
		}
	default:
		path := map[string]string{"github": "/branches", "gitlab": "/repository/branches", "bitbucket": "/refs/branches"}[c.Provider]
		list, whole, err = pages[ref](ctx, c, path)
	}
	if err != nil {
		return out, err
	}
	for _, b := range list {
		out.Branches = append(out.Branches, strings.TrimPrefix(b.Name, "refs/heads/"))
	}
	if !whole {
		out.Note = fmt.Sprintf("分支太多，只列出前 %d 个，其余的可以直接填写", len(list))
	}
	return out, nil
}

// crossing adds to a new request's payload that its branch is in from, and
// returns the client to send it with: GitLab is asked at the fork.
func (c *client) crossing(ctx context.Context, d *client, from *source, payload fields, q Request) (*client, error) {
	owner, name, _ := strings.Cut(from.full, "/")
	switch c.Provider {
	case "github":
		payload["head"] = owner + ":" + q.Repo.Branch
		payload["maintainer_can_modify"] = q.Maintainers
		if to, _, _ := strings.Cut(d.name(), "/"); strings.EqualFold(to, owner) {
			payload["head_repo"] = name
		}
	case Gitea:
		payload["head"] = owner + ":" + q.Repo.Branch
	case "gitlab":
		var v struct{ ID any }
		if err := d.get(ctx, "", &v); err != nil {
			return nil, err
		}
		if !numberID.MatchString(idOf(v.ID)) {
			return nil, errors.New("读不到上游项目的编号")
		}
		payload["target_project_id"] = json.Number(idOf(v.ID))
		payload["allow_collaboration"] = q.Maintainers
		return c, nil
	case "bitbucket":
		payload["source"].(fields)["repository"] = fields{"full_name": from.full}
	case "azure":
		payload["forkSource"] = fields{"name": "refs/heads/" + q.Repo.Branch, "repository": fields{"id": from.id}}
	}
	return d, nil
}

// LetsMaintainersPush reports a forge where the fork can let the people of
// the upstream repository push to the request's branch.
func (r Repository) LetsMaintainersPush() bool {
	return r.Provider == "github" || r.Provider == "gitlab"
}
