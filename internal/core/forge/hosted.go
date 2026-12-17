package forge

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

type member struct {
	Username, Name, Login, DisplayName string
	Display                            string `json:"display_name"`
	Vote                               int
}

func (u member) label() string { return first(u.Username, u.Login, u.Display, u.DisplayName, u.Name) }

type bitRef struct {
	Branch     struct{ Name string }
	Commit     struct{ Hash string }
	Repository struct {
		Full string `json:"full_name"`
	}
}

// The three hosts use different identifiers for list and detail routes.
// GitLab's id is global, whereas its MR URLs always use the project iid.
type hostedPull struct {
	ID, IID, PullRequestID                 int
	Title, Description, State, Status, SHA string
	Draft, IsDraft                         bool
	Reviewers                              []member

	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SourceID     int    `json:"source_project_id"`
	TargetID     int    `json:"target_project_id"`
	GitStatus    string `json:"detailed_merge_status"`
	Conflict     bool   `json:"has_conflicts"`
	Merged       string `json:"merged_at"`
	Closed       string `json:"closed_at"`
	Auto         bool   `json:"merge_when_pipeline_succeeds"`
	Pipeline     struct {
		ID     int
		Status string
		URL    string `json:"web_url"`
	} `json:"head_pipeline"`

	Source, Destination bitRef
	Participants        []struct {
		Approved bool
		State    string
		User     member
	}
	SourceRefName, TargetRefName, MergeStatus, ClosedDate string
	LastMergeSourceCommit                                 struct{ CommitID string }
	AutoCompleteSetBy                                     *member
	ForkSource                                            *struct{}
}

func (c *client) mapPull(h hostedPull) *PR {
	p := &PR{Forge: c.Provider, Title: h.Title, Body: h.Description, Draft: h.IsDraft || h.Draft, State: "open", MergedAt: parseTime(h.Merged), ClosedAt: parseTime(h.Closed)}
	switch strings.ToLower(first(h.Status, h.State)) {
	case "completed", "merged":
		p.State = "merged"
		if h.ClosedDate != "" {
			p.MergedAt = parseTime(h.ClosedDate)
		}
	case "abandoned", "closed", "superseded", "declined":
		p.State = "closed"
		if h.ClosedDate != "" {
			p.ClosedAt = parseTime(h.ClosedDate)
		}
	}
	for _, u := range h.Reviewers {
		p.Reviewers = append(p.Reviewers, u.label())
		if u.Vote < 0 {
			p.Review = "changes_requested"
		} else if u.Vote > 0 && p.Review == "" {
			p.Review = "approved"
		}
	}
	switch c.Provider {
	case "gitlab":
		p.Number, p.Branch, p.Base, p.Head, p.Auto = h.IID, h.SourceBranch, h.TargetBranch, h.SHA, h.Auto
		if h.GitStatus == "requested_changes" {
			p.Review = "changes_requested"
		}
	case "bitbucket":
		p.Number, p.Branch, p.Base, p.Head = h.ID, h.Source.Branch.Name, h.Destination.Branch.Name, h.Source.Commit.Hash
		for _, u := range h.Participants {
			if u.State == "changes_requested" {
				p.Review = "changes_requested"
			} else if u.Approved && p.Review == "" {
				p.Review = "approved"
			}
		}
	case "azure":
		p.Number, p.Branch, p.Base, p.Head, p.Auto = h.PullRequestID, strings.TrimPrefix(h.SourceRefName, "refs/heads/"), strings.TrimPrefix(h.TargetRefName, "refs/heads/"), h.LastMergeSourceCommit.CommitID, h.AutoCompleteSetBy != nil
	}
	if h.Conflict || h.GitStatus == "conflict" || h.MergeStatus == "conflicts" {
		p.Mergeable = "conflicting"
	} else if h.GitStatus == "mergeable" || h.MergeStatus == "succeeded" {
		p.Mergeable = "mergeable"
	}
	p.URL = c.Link(p.Number)
	return p
}

func (c *client) find(ctx context.Context, branch string) (int, error) {
	// Query active requests first so a reused branch cannot hide its open review.
	for _, open := range []bool{true, false} {
		var list []hostedPull
		q := url.Values{}
		switch c.Provider {
		case "gitlab":
			q.Set("source_branch", branch)
			q.Set("scope", "all")
			q.Set("order_by", "updated_at")
			q.Set("state", "all")
			if open {
				q.Set("state", "opened")
			}
			if err := c.get(ctx, c.collection+"?"+q.Encode(), &list); err != nil {
				return 0, err
			}
		case "bitbucket":
			q.Set("q", "source.branch.name="+strconv.Quote(branch))
			q.Set("sort", "-updated_on")
			if open {
				q.Set("state", "OPEN")
			} else {
				q.Add("state", "MERGED")
				q.Add("state", "DECLINED")
			}
			var page struct{ Values []hostedPull }
			if err := c.get(ctx, c.collection+"?"+q.Encode(), &page); err != nil {
				return 0, err
			}
			list = page.Values
		case "azure":
			q.Set("searchCriteria.sourceRefName", "refs/heads/"+branch)
			q.Set("searchCriteria.status", "all")
			if open {
				q.Set("searchCriteria.status", "active")
			}
			var page struct{ Value []hostedPull }
			if err := c.get(ctx, c.collection+"?"+q.Encode(), &page); err != nil {
				return 0, err
			}
			list = page.Value
		}
		for _, v := range list {
			p := c.mapPull(v)
			if p.Branch != branch || p.Number <= 0 || v.ForkSource != nil || v.SourceID != 0 && v.TargetID != 0 && v.SourceID != v.TargetID {
				continue
			}
			if n := v.Source.Repository.Full; n != "" && !strings.EqualFold(n, strings.TrimPrefix(c.Web, "https://bitbucket.org/")) {
				continue
			}
			if p.State != "open" {
				if open {
					continue
				}
				if head, e := git(ctx, c.dir, "rev-parse", "HEAD"); e == nil && p.Head != "" && !strings.HasPrefix(head, p.Head) {
					continue
				}
			}
			return p.Number, nil
		}
	}
	return 0, nil
}

func (c *client) lookup(ctx context.Context, branch string, n int) (*PR, error) {
	if n == 0 {
		var err error
		n, err = c.find(ctx, branch)
		if err != nil || n == 0 {
			return nil, err
		}
	}
	var h hostedPull
	if err := c.get(ctx, c.pull(n), &h); err != nil {
		return nil, err
	}
	p := c.mapPull(h)
	if p.Number != n {
		return nil, fmt.Errorf("返回的请求编号不匹配 #%d", n)
	}
	switch c.Provider {
	case "gitlab":
		c.gitlabInfo(ctx, p, h)
	case "bitbucket":
		c.bitbucketInfo(ctx, p)
	case "azure":
		c.azureInfo(ctx, p)
	}
	sortComments(p.Comments)
	return p, nil
}

func checkState(s string) string {
	switch strings.ToLower(s) {
	case "success", "succeeded", "successful", "passed":
		return "success"
	case "failure", "failed", "error", "stopped", "rejected", "canceled", "cancelled", "timed_out":
		return "failure"
	case "skipped", "neutral", "notapplicable":
		return "skipped"
	}
	return "pending"
}
func (p *PR) warn(label string, err error) bool {
	if err == nil {
		return false
	}
	p.Warning += label + "：" + err.Error() + "\n"
	return true
}
func (c *client) gitlabInfo(ctx context.Context, p *PR, h hostedPull) {
	path := c.pull(p.Number)
	var approvals struct{ Approved bool }
	if !p.warn("审批", c.get(ctx, path+"/approvals", &approvals)) && approvals.Approved && p.Review == "" {
		p.Review = "approved"
	}
	if h.Pipeline.ID > 0 {
		var jobs []struct {
			ID           int
			Name, Status string
			Web          string `json:"web_url"`
			Allow        bool   `json:"allow_failure"`
		}
		if p.warn("流水线", c.get(ctx, fmt.Sprintf("/pipelines/%d/jobs?per_page=100", h.Pipeline.ID), &jobs)) || len(jobs) == 0 {
			p.Checks = append(p.Checks, Check{Name: "流水线", State: checkState(h.Pipeline.Status), URL: h.Pipeline.URL})
		} else {
			for _, j := range jobs {
				state := checkState(j.Status)
				if j.Allow && (state == "failure" || j.Status == "manual") {
					state = "skipped"
				}
				p.Checks = append(p.Checks, Check{Name: j.Name, State: state, URL: j.Web, Job: strconv.Itoa(j.ID)})
			}
			if len(jobs) == 100 {
				p.Warning += "仅显示前 100 项检查\n"
			}
		}
	}
	var discussions []struct {
		ID    string
		Notes []struct {
			ID                           int
			Author                       member
			Body                         string
			System, Resolvable, Resolved bool
			Created                      string `json:"created_at"`
			Position                     struct {
				Path string `json:"new_path"`
				Line int    `json:"new_line"`
			}
		}
	}
	if p.warn("讨论", c.get(ctx, path+"/discussions?per_page=100", &discussions)) {
		return
	}
	if len(discussions) == 100 {
		p.Warning += "仅显示前 100 个讨论\n"
	}
	for _, d := range discussions {
		for _, n := range d.Notes {
			if n.System {
				continue
			}
			file := n.Position.Path
			if n.Position.Line > 0 {
				file += fmt.Sprint(":", n.Position.Line)
			}
			p.Comments = append(p.Comments, Comment{ID: strconv.Itoa(n.ID), Thread: d.ID, Body: n.Body, Author: n.Author.label(), Path: file, At: parseTime(n.Created), Resolvable: n.Resolvable, Resolved: n.Resolved})
		}
	}
}

func (c *client) bitbucketInfo(ctx context.Context, p *PR) {
	var checks struct {
		Next   string
		Values []struct{ Name, Key, State, URL string }
	}
	if p.Head != "" && !p.warn("检查", c.get(ctx, "/commit/"+url.PathEscape(p.Head)+"/statuses?pagelen=100", &checks)) {
		for _, s := range checks.Values {
			p.Checks = append(p.Checks, Check{Name: first(s.Name, s.Key), URL: s.URL, State: checkState(s.State)})
		}
		if checks.Next != "" {
			p.Warning += "仅显示前 100 项检查\n"
		}
	}
	var comments struct {
		Next   string
		Values []struct {
			ID      int
			Deleted bool
			User    member
			Content struct{ Raw string }
			Created string `json:"created_on"`
			Inline  struct {
				Path string
				To   int
			}
			Resolution *struct{}
		}
	}
	if p.warn("评论", c.get(ctx, c.pull(p.Number)+"/comments?pagelen=100", &comments)) {
		return
	}
	if comments.Next != "" {
		p.Warning += "仅显示前 100 条评论\n"
	}
	for _, n := range comments.Values {
		if n.Deleted {
			continue
		}
		id := strconv.Itoa(n.ID)
		p.Comments = append(p.Comments, Comment{ID: id, Thread: id, Body: n.Content.Raw, Author: n.User.label(), Path: n.Inline.Path, At: parseTime(n.Created), Resolvable: true, Resolved: n.Resolution != nil})
	}
}

func (c *client) azureInfo(ctx context.Context, p *PR) {
	path := c.pull(p.Number)
	var checks struct {
		Value []struct {
			ID               int
			State, TargetURL string
			Context          struct{ Genre, Name string }
		}
	}
	if !p.warn("检查", c.get(ctx, path+"/statuses", &checks)) && len(checks.Value) == 0 && p.Head != "" {
		p.warn("提交状态", c.get(ctx, "/commits/"+url.PathEscape(p.Head)+"/statuses", &checks))
	}
	sort.SliceStable(checks.Value, func(i, j int) bool { return checks.Value[i].ID > checks.Value[j].ID })
	seen := map[string]bool{}
	for _, s := range checks.Value {
		name := strings.TrimPrefix(s.Context.Genre+"/"+s.Context.Name, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		p.Checks = append(p.Checks, Check{Name: name, URL: s.TargetURL, State: checkState(s.State)})
	}
	var threads struct {
		Value []struct {
			ID            int
			Status        string
			ThreadContext struct{ FilePath string }
			Comments      []struct {
				ID                                  int
				Author                              member
				Content, PublishedDate, CommentType string
				IsDeleted                           bool
			}
		}
	}
	if p.warn("讨论", c.get(ctx, path+"/threads", &threads)) {
		return
	}
	for _, t := range threads.Value {
		for _, n := range t.Comments {
			if n.IsDeleted || n.CommentType == "system" {
				continue
			}
			p.Comments = append(p.Comments, Comment{ID: fmt.Sprintf("%d-%d", t.ID, n.ID), Thread: strconv.Itoa(t.ID), Root: strconv.Itoa(t.Comments[0].ID), Author: n.Author.label(), Body: n.Content, At: parseTime(n.PublishedDate), Path: t.ThreadContext.FilePath, Resolvable: t.Status != "", Resolved: t.Status != "" && t.Status != "active" && t.Status != "pending"})
		}
	}
}
