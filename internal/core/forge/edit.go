package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Label is a label of a pull request or its repository; ID is what Gitea
// names it by, "" elsewhere.
type Label struct{ ID, Name string }

// HasLabels reports a forge whose pull requests have labels.
func (r Repository) HasLabels() bool { return r.Provider != "bitbucket" }

// ListsLabels reports a forge that can say which labels a repository has.
func (r Repository) ListsLabels() bool { return r.HasLabels() && r.Provider != "azure" }

// labelsOf reads the labels in a request: names on GitLab, objects elsewhere.
func labelsOf(raw json.RawMessage) []Label {
	var names []string
	var out []Label
	if json.Unmarshal(raw, &names) == nil {
		for _, n := range names {
			out = append(out, Label{Name: n})
		}
		return out
	}
	var list []struct {
		ID   any
		Name string
	}
	json.Unmarshal(raw, &list)
	for _, l := range list {
		out = append(out, Label{ID: idOf(l.ID), Name: l.Name})
	}
	return out
}

// fresh reads the request again, for what a change replaces as a whole.
func (c *client) fresh(ctx context.Context, n int) (*PR, hostedPull, error) {
	var h hostedPull
	if c.Provider != "github" && c.Provider != Gitea {
		if err := c.get(ctx, c.pull(n), &h); err != nil {
			return nil, h, err
		}
		p := c.mapPull(h)
		if p.Number != n {
			return nil, h, fmt.Errorf("返回的请求编号不匹配 #%d", n)
		}
		return p, h, nil
	}
	var g giteaPull
	if err := c.get(ctx, c.pull(n), &g); err != nil {
		return nil, h, err
	}
	if g.Number != n {
		return nil, h, fmt.Errorf("返回的请求编号不匹配 #%d", n)
	}
	return &PR{Forge: c.Provider, Number: n, Title: g.Title, Body: g.Body, Draft: c.draft(g), State: g.State, Branch: g.Head.Ref, Base: g.Base.Ref, Head: g.Head.SHA}, h, nil
}

func (c *client) draft(g giteaPull) bool {
	return g.Draft || c.Provider == Gitea && wip(g.Title)
}

// words is text as it compares: a forge may send other line ends.
func words(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

var errChanged = errors.New("请求已被别人修改，请刷新后重新编辑")

// edit changes the title, description and target branch. What was changed
// elsewhere since the user read it is not written over.
func (c *client) edit(ctx context.Context, q Request) error {
	p, title, base := q.PR, strings.TrimSpace(q.Title), strings.TrimSpace(q.Base)
	if title == "" || base == "" {
		return errors.New("请填写标题和目标分支")
	}
	now, h, err := c.fresh(ctx, p.Number)
	if err != nil {
		return err
	}
	if words(now.Title) != words(p.Title) || words(now.Body) != words(p.Body) || now.Base != p.Base {
		return errChanged
	}
	newTitle, newBody, newBase := title != now.Title, words(q.Body) != words(now.Body), base != now.Base
	if !newTitle && !newBody && !newBase {
		return errors.New("没有改动")
	}
	if c.Provider == "bitbucket" {
		h.Title, h.Description = title, q.Body
		return c.bitbucketPut(ctx, p.Number, h, base, now.Draft)
	}
	name := map[string][3]string{"github": {"title", "body", "base"}, Gitea: {"title", "body", "base"},
		"gitlab": {"title", "description", "target_branch"}, "azure": {"title", "description", "targetRefName"}}[c.Provider]
	data := fields{}
	if newTitle {
		data[name[0]] = title
	}
	if newBody {
		data[name[1]] = q.Body
	}
	method := "PATCH"
	if c.Provider == "gitlab" {
		method = "PUT"
	}
	if c.Provider == "azure" && newBase {
		// Azure takes a new target only on its own.
		if err := c.call(ctx, method, c.pull(p.Number), fields{name[2]: "refs/heads/" + base}, nil); err != nil {
			return err
		}
	} else if newBase {
		data[name[2]] = base
	}
	if len(data) == 0 {
		return nil
	}
	err = c.call(ctx, method, c.pull(p.Number), data, nil)
	if err != nil && c.Provider == "azure" && newBase {
		return fmt.Errorf("目标分支已更改，但标题或说明没有保存：%w", err)
	}
	return err
}

// bitbucketPut writes the request back as a whole, with the reviewers it has:
// what an update leaves out must not be lost.
func (c *client) bitbucketPut(ctx context.Context, n int, h hostedPull, base string, draft bool) error {
	ids := []string{}
	for _, u := range h.Reviewers {
		if u.key() == "" {
			return errors.New("读不全现有的审阅人，没有改动")
		}
		ids = append(ids, u.key())
	}
	var after hostedPull
	if err := c.call(ctx, "PUT", c.pull(n), fields{"title": h.Title, "description": h.Description, "draft": draft, "reviewers": bitbucketPeople(ids),
		"destination": fields{"branch": fields{"name": base}}}, &after); err != nil {
		return err
	}
	if after.ID == n && after.Draft != draft {
		return errDraft(draft)
	}
	return nil
}

func errDraft(on bool) error {
	if on {
		return errors.New("平台没有把请求转为草稿，请在浏览器里操作")
	}
	return errors.New("平台仍把请求当作草稿，请在浏览器里操作")
}

var (
	gitlabDraft = regexp.MustCompile(`(?i)^\s*(?:(?:draft|wip)\s*:|\[(?:draft|wip)\]|\((?:draft|wip)\)|draft\s+-\s)\s*`)
	giteaDraft  = regexp.MustCompile(`(?i)^\s*(?:wip:|\[wip\])\s*`)
)

// readyTitle is title without what marks a draft in it.
func readyTitle(provider, title string) string {
	mark := giteaDraft
	if provider == "gitlab" {
		mark = gitlabDraft
	}
	for {
		next := mark.ReplaceAllString(title, "")
		if next == title {
			return strings.TrimSpace(title)
		}
		title = next
	}
}

// setDraft makes the request a draft or ready for review. GitLab and Gitea
// keep it in the title.
func (c *client) setDraft(ctx context.Context, p *PR, on bool) error {
	if p.State != "open" {
		return errors.New("只能调整开放中的请求的草稿状态")
	}
	path := c.pull(p.Number)
	switch c.Provider {
	case "github":
		name := "markPullRequestReadyForReview"
		if on {
			name = "convertPullRequestToDraft"
		}
		return c.call(ctx, "POST", "graphql", fields{"query": "mutation($id:ID!){" + name + "(input:{pullRequestId:$id}){clientMutationId}}", "variables": fields{"id": p.NodeID}}, nil)
	case "azure":
		return c.call(ctx, "PATCH", path, fields{"isDraft": on}, nil)
	}
	now, h, err := c.fresh(ctx, p.Number)
	if err != nil || now.Draft == on {
		return err
	}
	if c.Provider == "bitbucket" {
		return c.bitbucketPut(ctx, p.Number, h, now.Base, on)
	}
	title := readyTitle(c.Provider, now.Title)
	if title == "" {
		return errors.New("标题里只有草稿标记，请先填写标题")
	}
	method, prefix := "PATCH", "WIP: "
	if c.Provider == "gitlab" {
		method, prefix = "PUT", "Draft: "
	}
	if on {
		title = prefix + title
	}
	if c.Provider == "gitlab" {
		var after hostedPull
		if err := c.call(ctx, method, path, fields{"title": title}, &after); err != nil {
			return err
		}
		if after.IID == p.Number && after.Draft != on {
			return errDraft(on)
		}
		return nil
	}
	var after giteaPull
	if err := c.call(ctx, method, path, fields{"title": title}, &after); err != nil {
		return err
	}
	if after.Number == p.Number && c.draft(after) != on {
		return errDraft(on) // the server has prefixes of its own
	}
	return nil
}

// labels are the ones the repository offers.
func (c *client) labels(ctx context.Context) (Result, error) {
	var out Result
	if !c.ListsLabels() {
		return out, unsupported
	}
	type label struct {
		ID   any
		Name string
	}
	var list []label
	var err error
	whole := true
	if c.Provider == Gitea {
		read := func(get func(int, *[]label) error) error {
			for page := 1; page <= 2*pagesMax; page++ {
				var one []label
				if err := get(page, &one); err != nil || len(one) == 0 {
					return err
				}
				list = append(list, one...)
			}
			whole = false
			return nil
		}
		err = read(func(page int, to *[]label) error {
			return c.get(ctx, fmt.Sprintf("/labels?limit=50&page=%d", page), to)
		})
		if err == nil {
			// An owner that is a person has none, and says so with a refusal.
			if e := read(func(page int, to *[]label) error {
				return c.g.get(ctx, fmt.Sprintf("/orgs/%s/labels?limit=50&page=%d", url.PathEscape(c.g.owner), page), to)
			}); e != nil && !refused(e) {
				out.Note = "没能读取组织的标签：" + e.Error()
			}
		}
	} else {
		list, whole, err = pages[label](ctx, c, "/labels")
	}
	if err != nil {
		return out, err
	}
	if !whole {
		out.Note = fmt.Sprintf("标签太多，只列出前 %d 个", len(list))
	}
	for _, l := range list {
		out.Labels = append(out.Labels, Label{ID: idOf(l.ID), Name: l.Name})
	}
	return out, nil
}

// setLabel puts a label on the request or takes it off.
func (c *client) setLabel(ctx context.Context, p *PR, l Label, on bool) error {
	if strings.TrimSpace(l.Name) == "" {
		return errors.New("请选择标签")
	}
	issue := fmt.Sprintf("/issues/%d/labels", p.Number)
	key := l.Name
	add := fields{"labels": []string{l.Name}}
	switch c.Provider {
	case Gitea:
		if !numberID.MatchString(l.ID) {
			return errors.New("请从列表里选择标签")
		}
		key, add = l.ID, fields{"labels": []json.Number{json.Number(l.ID)}}
	case "github":
	case "gitlab":
		name := "remove_labels"
		if on {
			name = "add_labels"
		}
		return c.call(ctx, "PUT", c.pull(p.Number), fields{name: l.Name}, nil)
	case "azure":
		issue, add = c.pull(p.Number)+"/labels", fields{"name": l.Name}
	default:
		return unsupported
	}
	if on {
		return c.call(ctx, "POST", issue, add, nil)
	}
	return c.call(ctx, "DELETE", issue+"/"+url.PathEscape(key), nil, nil)
}

// Spot is a line of a file's diff a comment is on: Old and New are its
// number before and after the change, 0 where it is in only one of them.
type Spot struct{ Old, New, Width int }

// lineComment starts a discussion on one line of the diff.
func (c *client) lineComment(ctx context.Context, q Request) error {
	p, it, at := q.PR, q.Item, q.Spot
	if it.Path == "" || at.Old < 1 && at.New < 1 {
		return errors.New("请选择要评论的行")
	}
	if strings.TrimSpace(q.Body) == "" {
		return errors.New("请填写评论内容")
	}
	var h struct {
		Refs struct {
			Base  string `json:"base_sha"`
			Start string `json:"start_sha"`
			Head  string `json:"head_sha"`
		} `json:"diff_refs"`
	}
	if c.Provider == "gitlab" {
		if err := c.get(ctx, c.pull(p.Number), &h); err != nil {
			return err
		}
		if h.Refs.Head != p.Head {
			return errChangedHead
		}
	} else {
		now, _, err := c.fresh(ctx, p.Number)
		if err != nil {
			return err
		}
		if now.Head != p.Head {
			return errChangedHead
		}
	}
	path := c.pull(p.Number)
	switch c.Provider {
	case "github":
		side, line := "RIGHT", at.New
		if line == 0 {
			side, line = "LEFT", at.Old
		}
		return c.call(ctx, "POST", path+"/comments", fields{"body": q.Body, "commit_id": p.Head, "path": it.Path, "line": line, "side": side}, nil)
	case Gitea:
		on := fields{"path": it.Path, "body": q.Body, "new_position": at.New}
		if at.New == 0 {
			on = fields{"path": it.Path, "body": q.Body, "old_position": at.Old}
		}
		return c.call(ctx, "POST", path+"/reviews", fields{"event": "COMMENT", "commit_id": p.Head, "comments": []fields{on}}, nil)
	case "gitlab":
		position := fields{"position_type": "text", "base_sha": h.Refs.Base, "start_sha": h.Refs.Start, "head_sha": h.Refs.Head, "new_path": it.Path, "old_path": first(it.OldPath, it.Path)}
		if at.New > 0 {
			position["new_line"] = at.New
		}
		if at.Old > 0 {
			position["old_line"] = at.Old
		}
		return c.call(ctx, "POST", path+"/discussions", fields{"body": q.Body, "position": position}, nil)
	case "bitbucket":
		on := fields{"path": it.Path, "to": at.New}
		if at.New == 0 {
			on = fields{"path": first(it.OldPath, it.Path), "from": at.Old}
		}
		return c.call(ctx, "POST", path+"/comments", fields{"content": fields{"raw": q.Body}, "inline": on}, nil)
	case "azure":
		side, line := "right", at.New
		if line == 0 {
			side, line = "left", at.Old
		}
		return c.call(ctx, "POST", path+"/threads", fields{"status": 1, "comments": []fields{{"content": q.Body, "commentType": 1, "parentCommentId": 0}},
			"threadContext": fields{"filePath": "/" + strings.TrimPrefix(it.Path, "/"), side + "FileStart": fields{"line": line, "offset": 1}, side + "FileEnd": fields{"line": line, "offset": at.Width + 1}}}, nil)
	}
	return unsupported
}

var errChangedHead = errors.New("请求有了新提交，请刷新后重新选择行")

// ReadyToMerge reports whether a request Alcove merges by itself may be
// merged now, and what it still waits for. approval asks for someone to
// have approved it.
func (p *PR) ReadyToMerge(approval bool) (bool, string) {
	switch {
	case p.Draft:
		return false, "请求是草稿"
	case p.Warning != "" || len(p.Checks) >= pagesMax*100:
		return false, "评审或检查没有读全"
	case p.Mergeable == "conflicting":
		return false, "有合并冲突"
	case p.Review == "changes_requested":
		return false, "有人要求修改"
	case approval && p.Review != "approved":
		return false, "还没有人批准"
	case slices.ContainsFunc(p.Checks, func(c Check) bool { return c.State == "failure" }):
		return false, "检查没有通过"
	case p.ChecksState() == "pending":
		return false, "检查还在进行"
	}
	return true, ""
}
