package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func first[T comparable](vs ...T) T {
	var zero T
	for _, v := range vs {
		if v != zero {
			return v
		}
	}
	return zero
}

type member struct {
	Username, Name, Login, DisplayName string
	Display                            string `json:"display_name"`
	Nickname, UUID                     string
	Vote                               int
	ID                                 any // a number on GitLab, a GUID on Azure
}

// key is what the forge's API names the user by.
func (u member) key() string { return first(strings.Trim(u.UUID, "{}"), idOf(u.ID)) }

// nobody is the Azure identity that takes an auto-complete back.
const nobody = "00000000-0000-0000-0000-000000000000"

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
	Labels                                 json.RawMessage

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
		ID      int
		Project int `json:"project_id"`
		Status  string
		URL     string `json:"web_url"`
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
	ForkSource                                            *struct{ Repository struct{ ID string } }
	Repository                                            struct{ Project struct{ ID string } }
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
		p.review(Person{ID: u.key(), Name: u.label()})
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
		p.Number, p.Branch, p.Base, p.Head, p.Auto = h.PullRequestID, strings.TrimPrefix(h.SourceRefName, "refs/heads/"), strings.TrimPrefix(h.TargetRefName, "refs/heads/"), h.LastMergeSourceCommit.CommitID, h.AutoCompleteSetBy != nil && h.AutoCompleteSetBy.key() != nobody
	}
	if h.Conflict || h.GitStatus == "conflict" || h.MergeStatus == "conflicts" {
		p.Mergeable = "conflicting"
	} else if h.GitStatus == "mergeable" || h.MergeStatus == "succeeded" {
		p.Mergeable = "mergeable"
	}
	p.Labels = labelsOf(h.Labels)
	p.URL = c.Link(p.Number)
	return p
}

// find is the number of the branch's request: from this repository, or from
// its fork from.
func (c *client) find(ctx context.Context, branch string, from *source) (int, error) {
	home := source{full: strings.TrimPrefix(c.Web, c.root+"/")}
	if from != nil {
		home = *from
	}
	// Query active requests first so a reused branch cannot hide its open review.
	for _, open := range []bool{true, false} {
		var list []hostedPull
		q := url.Values{}
		switch c.Provider {
		case "gitlab":
			q.Set("source_branch", branch)
			q.Set("scope", "all")
			q.Set("order_by", "updated_at")
			q.Set("per_page", "100")
			q.Set("state", "all")
			if open {
				q.Set("state", "opened")
			}
			if err := c.get(ctx, c.collection+"?"+q.Encode(), &list); err != nil {
				return 0, err
			}
		case "bitbucket":
			q.Set("q", "source.branch.name="+strconv.Quote(branch)+" AND source.repository.full_name="+strconv.Quote(home.full))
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
			if from != nil {
				q.Set("searchCriteria.sourceRepositoryId", from.id)
			}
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
			if p.Branch != branch || p.Number <= 0 {
				continue
			}
			if from == nil && (v.ForkSource != nil || v.SourceID != 0 && v.TargetID != 0 && v.SourceID != v.TargetID) {
				continue
			}
			if from != nil && (c.Provider == "gitlab" && strconv.Itoa(v.SourceID) != from.id ||
				c.Provider == "azure" && (v.ForkSource == nil || !strings.EqualFold(v.ForkSource.Repository.ID, from.id))) {
				continue
			}
			if n := v.Source.Repository.Full; c.Provider == "bitbucket" && (n != "" || from != nil) && !strings.EqualFold(n, home.full) {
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

func (c *client) lookup(ctx context.Context, branch string, n int, from *source) (*PR, error) {
	if n == 0 {
		var err error
		n, err = c.find(ctx, branch, from)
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
		c.azureInfo(ctx, p, h.Repository.Project.ID)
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

// warn records that the verdict or the checks could not be read, note that
// something else could not.
func (p *PR) warn(label string, err error) bool { return addLine(&p.Warning, label, err) }
func (p *PR) note(label string, err error) bool { return addLine(&p.Note, label, err) }

func addLine(to *string, label string, err error) bool {
	if err == nil {
		return false
	}
	*to += label + "：" + err.Error() + "\n"
	return true
}

// pagesMax bounds how much of a list is read: a thousand entries.
const pagesMax = 10

// pages reads a list page after page; whole is false when it goes on after
// the last one read.
func pages[T any](ctx context.Context, c *client, path string) (all []T, whole bool, err error) {
	for page := 1; page <= pagesMax; page++ {
		if c.Provider == "bitbucket" {
			var one struct {
				Next   string
				Values []T
			}
			if err := c.get(ctx, fmt.Sprintf("%s?pagelen=100&page=%d", path, page), &one); err != nil {
				return all, false, err
			}
			if all = append(all, one.Values...); one.Next == "" {
				return all, true, nil
			}
			continue
		}
		var one []T
		if err := c.get(ctx, fmt.Sprintf("%s?per_page=100&page=%d", path, page), &one); err != nil {
			return all, false, err
		}
		if all = append(all, one...); len(one) < 100 {
			return all, true, nil
		}
	}
	return all, false, nil
}

func (c *client) gitlabInfo(ctx context.Context, p *PR, h hostedPull) {
	path := c.pull(p.Number)
	var approvals struct{ Approved bool }
	if !p.warn("审批", c.get(ctx, path+"/approvals", &approvals)) && approvals.Approved && p.Review == "" {
		p.Review = "approved"
	}
	// Who asked for changes: the approvals do not say.
	var reviewers []struct{ State string }
	if !p.warn("审阅人", c.get(ctx, path+"/reviewers?per_page=100", &reviewers)) {
		for _, r := range reviewers {
			if r.State == "requested_changes" {
				p.Review = "changes_requested"
			}
		}
	}
	if h.Pipeline.ID > 0 {
		type job struct {
			ID           int
			Name, Status string
			Web          string `json:"web_url"`
			Allow        bool   `json:"allow_failure"`
		}
		pipeline, project := fmt.Sprintf("/pipelines/%d/jobs", h.Pipeline.ID), ""
		if h.Pipeline.Project > 0 && h.TargetID > 0 && h.Pipeline.Project != h.TargetID {
			// It ran in the fork the request came from.
			project = strconv.Itoa(h.Pipeline.Project)
			pipeline = c.root + "/api/v4/projects/" + project + pipeline
		}
		jobs, whole, err := pages[job](ctx, c, pipeline)
		if p.warn("流水线", err) || len(jobs) == 0 {
			p.Checks = append(p.Checks, Check{Name: "流水线", State: checkState(h.Pipeline.Status), URL: h.Pipeline.URL})
		} else {
			for _, j := range jobs {
				state := checkState(j.Status)
				if j.Allow && (state == "failure" || j.Status == "manual") {
					state = "skipped"
				}
				p.Checks = append(p.Checks, Check{Name: j.Name, State: state, URL: j.Web, Job: strconv.Itoa(j.ID), Run: project})
			}
			if !whole {
				p.Note += fmt.Sprintf("仅显示前 %d 项检查\n", len(jobs))
			}
		}
	}
	type discussion struct {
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
	discussions, whole, err := pages[discussion](ctx, c, path+"/discussions")
	if p.note("讨论", err) {
		return
	}
	if !whole {
		p.Note += fmt.Sprintf("仅显示前 %d 个讨论\n", len(discussions))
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
	type status struct{ Name, Key, State, URL string }
	if p.Head != "" {
		checks, whole, err := pages[status](ctx, c, "/commit/"+url.PathEscape(p.Head)+"/statuses")
		if !p.warn("检查", err) && !whole {
			p.Note += fmt.Sprintf("仅显示前 %d 项检查\n", len(checks))
		}
		for _, s := range checks {
			ck := Check{Name: first(s.Name, s.Key), URL: s.URL, State: checkState(s.State)}
			if m := bitbucketRun.FindStringSubmatch(s.URL); m != nil && strings.EqualFold(c.root+"/"+m[1], c.Web) {
				ck.Job = m[2]
			}
			p.Checks = append(p.Checks, ck)
		}
	}
	type comment struct {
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
	comments, whole, err := pages[comment](ctx, c, c.pull(p.Number)+"/comments")
	if p.note("评论", err) {
		return
	}
	if !whole {
		p.Note += fmt.Sprintf("仅显示前 %d 条评论\n", len(comments))
	}
	for _, n := range comments {
		if n.Deleted {
			continue
		}
		id := strconv.Itoa(n.ID)
		p.Comments = append(p.Comments, Comment{ID: id, Thread: id, Body: n.Content.Raw, Author: n.User.label(), Path: n.Inline.Path, At: parseTime(n.Created), Resolvable: true, Resolved: n.Resolution != nil})
	}
}

func (c *client) azureInfo(ctx context.Context, p *PR, project string) {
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
		ck := Check{Name: name, URL: s.TargetURL, State: checkState(s.State)}
		if m := azureRun.FindStringSubmatch(s.TargetURL); m != nil && strings.EqualFold(m[1], c.project) {
			ck.Job = m[2]
		}
		p.Checks = append(p.Checks, ck)
	}
	c.azureBuilds(ctx, p, project)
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
	if p.note("讨论", c.get(ctx, path+"/threads", &threads)) {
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

// azureBuilds adds the builds a branch policy runs for the request: Azure
// keeps them with the policy, apart from the statuses others report.
func (c *client) azureBuilds(ctx context.Context, p *PR, project string) {
	if project == "" || p.State != "open" {
		return
	}
	var list struct {
		Value []struct {
			EvaluationID, Status string
			Configuration        struct {
				Type     struct{ DisplayName string }
				Settings struct{ DisplayName string }
			}
			Context struct {
				BuildID             int
				BuildDefinitionName string
				IsExpired           bool
			}
		}
	}
	artifact := fmt.Sprintf("vstfs:///CodeReview/CodeReviewId/%s/%d", project, p.Number)
	if p.warn("构建策略", c.get(ctx, c.project+"/_apis/policy/evaluations?artifactId="+url.QueryEscape(artifact), &list)) {
		return
	}
	for _, v := range list.Value {
		if v.Configuration.Type.DisplayName != "Build" || v.Status == "notApplicable" {
			continue
		}
		ck := Check{Name: first(v.Configuration.Settings.DisplayName, v.Context.BuildDefinitionName, "构建"), Run: v.EvaluationID, State: "pending"}
		switch {
		case v.Context.IsExpired: // the target moved on: it has to run again
		case v.Status == "approved":
			ck.State = "success"
		case v.Status == "rejected", v.Status == "broken":
			ck.State = "failure"
		}
		if v.Context.BuildID > 0 {
			ck.Job = strconv.Itoa(v.Context.BuildID)
			ck.URL = c.project + "/_build/results?buildId=" + ck.Job
		}
		p.Checks = append(p.Checks, ck)
	}
}
