package forge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

// What Gitea and GitLab do in their own way: each step is checked against
// the server's answer, since an older version ignores what it does not know.

func (c *client) giteaVersion(ctx context.Context) (string, error) {
	var v struct{ Version string }
	err := c.g.get(ctx, "/version", &v)
	return v.Version, err
}

// giteaNumber is the Gitea version a server answers; Forgejo names the one
// it is made from after its own.
var (
	giteaNumber   = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)`)
	forgejoNumber = regexp.MustCompile(`\+gitea-([0-9]+)\.([0-9]+)`)
)

// schedulesMerge reports that version (1.17 and later) knows how to merge
// once the checks pass; an older one takes the same request as a merge now.
func schedulesMerge(version string) bool {
	m := forgejoNumber.FindStringSubmatch(version)
	if m == nil {
		m = giteaNumber.FindStringSubmatch(version)
	}
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 1 || major == 1 && minor >= 17
}

func (c *client) giteaAction(ctx context.Context, q Request) error {
	p, cm := q.PR, q.Comment
	path := c.pull(p.Number)
	switch q.Action {
	case "auto":
		version, err := c.giteaVersion(ctx)
		if err != nil {
			return err
		}
		if !schedulesMerge(version) {
			return fmt.Errorf("Gitea %s 不支持自动合并（需要 1.17 以上），没有提交", version)
		}
		return c.call(ctx, "POST", path+"/merge", fields{"Do": q.Method, "head_commit_id": p.Head, "merge_when_checks_succeed": true}, nil)
	case "cancelAuto":
		err := c.call(ctx, "DELETE", path+"/merge", nil, nil)
		if missing(err) {
			return errors.New("此请求没有开启自动合并")
		}
		return err
	case "resolve", "unresolve":
		if !jobID.MatchString(cm.Root) {
			return errors.New("找不到原讨论")
		}
		err := c.call(ctx, "POST", "/pulls/comments/"+cm.Root+"/"+q.Action, nil, nil)
		if missing(err) {
			return errors.New("此 Gitea 版本没有开放解决讨论的接口，或者你没有权限；请在浏览器里操作")
		}
		return err
	case "reply":
		if !jobID.MatchString(cm.Root) || !jobID.MatchString(cm.Thread) {
			return errors.New("找不到原讨论")
		}
		err := c.call(ctx, "POST", path+"/comments/"+cm.Root+"/replies", fields{"body": q.Body}, nil)
		if !missing(err) {
			return err
		}
		return c.giteaLineReply(ctx, q)
	}
	return unsupported
}

// giteaLineReply answers a discussion on a server without replies in its
// API: Gitea shows the comments on one line as one discussion.
func (c *client) giteaLineReply(ctx context.Context, q Request) error {
	path := c.pull(q.PR.Number) + "/reviews"
	var lines []struct {
		ID       int64
		Path     string
		Position int
		Original int `json:"original_position"`
	}
	if err := c.get(ctx, path+"/"+q.Comment.Thread+"/comments", &lines); err != nil {
		return err
	}
	for _, l := range lines {
		if strconv.FormatInt(l.ID, 10) != q.Comment.Root || l.Position == 0 && l.Original == 0 {
			continue
		}
		at := fields{"path": l.Path, "body": q.Body, "new_position": l.Position}
		if l.Position == 0 { // on a line the request removes
			at = fields{"path": l.Path, "body": q.Body, "old_position": l.Original}
		}
		return c.call(ctx, "POST", path, fields{"event": "COMMENT", "commit_id": q.PR.Head, "comments": []fields{at}}, nil)
	}
	return errors.New("找不到原讨论所在的行，请刷新后重试")
}

// gitlabChanges asks for changes the only way GitLab's REST API has, the
// quick action of a note, and reads back that it was taken.
func (c *client) gitlabChanges(ctx context.Context, p *PR) error {
	path := c.pull(p.Number)
	var me member
	if err := c.get(ctx, c.root+"/api/v4/user", &me); err != nil {
		return err
	}
	if err := c.call(ctx, "POST", path+"/notes", fields{"body": "/submit_review requested_changes"}, nil); err != nil {
		return err
	}
	var reviewers []struct {
		User  member
		State string
	}
	if err := c.get(ctx, path+"/reviewers?per_page=100", &reviewers); err != nil {
		return err
	}
	for _, r := range reviewers {
		if r.User.key() == me.key() && me.key() != "" && r.State == "requested_changes" {
			return nil
		}
	}
	return errors.New("GitLab 没有记下「请求修改」：需要你是此请求的审阅人并能批准它，旧版 GitLab 不支持")
}
