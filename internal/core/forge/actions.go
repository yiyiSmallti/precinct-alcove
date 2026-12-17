package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Request is a snapshot of the target the user saw at confirmation time.
type Request struct {
	Repo                              Repository
	PR                                *PR
	Action, Title, Body, Base, Method string
	Page                              int
	Draft                             bool
	Reviewers                         []string
	Comment                           Comment
	Check                             Check
}

type Item struct{ Label, Detail string }
type Result struct {
	Created int
	Items   []Item
	Log     string
	More    bool
}

func (r Repository) Methods() []string {
	switch r.Provider {
	case "gitlab":
		return []string{"merge", "squash"}
	case "bitbucket":
		return []string{"merge", "squash", "fast_forward"}
	default:
		return []string{"merge", "squash", "rebase"}
	}
}

var unsupported = errors.New("此平台不支持这项操作")
var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var jobID = regexp.MustCompile(`^[1-9][0-9]*$`)

func Execute(ctx context.Context, dir string, o Options, q Request) (Result, error) {
	r, err := originOf(ctx, dir)
	if err != nil {
		return Result{}, err
	}
	repo, _, err := identify(r, o)
	if err != nil {
		return Result{}, err
	}
	if repo.Web != q.Repo.Web || repo.Provider != q.Repo.Provider {
		return Result{}, errors.New("仓库已变化，请重新打开工作台")
	}
	c, err := connect(ctx, dir, r, o)
	if err != nil {
		return Result{}, err
	}
	if c == nil {
		return Result{}, errors.New("未识别到 Gitea 服务，请检查仓库和平台设置")
	}
	if q.Action == "create" {
		branch, err := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil || branch != q.Repo.Branch {
			return Result{}, errors.New("当前分支已变化，请重新打开工作台")
		}
		return c.create(ctx, q)
	}
	p := q.PR
	if p == nil || p.Number < 1 || !strings.EqualFold(strings.TrimSuffix(p.URL, "/"), repo.Link(p.Number)) || repo.Provider != p.Forge {
		return Result{}, errors.New("此请求与当前 origin 不匹配")
	}
	switch q.Action {
	case "files", "commits":
		return c.list(ctx, q)
	case "log", "rerun":
		return c.job(ctx, q)
	case "comment", "reply", "changes":
		if strings.TrimSpace(q.Body) == "" && !(q.Action == "changes" && c.Provider == "azure") {
			return Result{}, errors.New("请填写评论内容")
		}
	case "merge", "auto":
		if p.State != "open" || p.Draft || p.Head == "" || !slices.Contains(repo.Methods(), q.Method) {
			return Result{}, errors.New("请检查分支、草稿状态和合并方式")
		}
	}
	if q.Action == "reply" || q.Action == "resolve" || q.Action == "unresolve" {
		if !safeID.MatchString(q.Comment.Thread) || !slices.Contains(p.Comments, q.Comment) {
			return Result{}, errors.New("找不到原讨论")
		}
	}
	return Result{}, c.mutate(ctx, q)
}

func (c *client) create(ctx context.Context, q Request) (Result, error) {
	title, base, head := strings.TrimSpace(q.Title), strings.TrimSpace(q.Base), q.Repo.Branch
	if title == "" || head == "" || base == "" || base == head {
		return Result{}, errors.New("请填写标题，并选择不同的源分支和目标分支")
	}
	var reviewers []fields
	var payload fields
	switch c.Provider {
	case "github", "gitea":
		payload = fields{"head": head, "base": base, "title": title, "body": q.Body}
		if c.Provider == "github" {
			payload["draft"] = q.Draft
		} else if q.Draft && !wip(title) {
			payload["title"] = "WIP: " + title
		}
	case "gitlab":
		if q.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
			title = "Draft: " + title
		}
		payload = fields{"source_branch": head, "target_branch": base, "title": title, "description": q.Body}
		var ids []int
		for _, id := range q.Reviewers {
			n, e := strconv.Atoi(id)
			if e != nil || n < 1 {
				return Result{}, errors.New("GitLab 审阅人须填写数字用户 ID")
			}
			ids = append(ids, n)
		}
		if len(ids) > 0 {
			payload["reviewer_ids"] = ids
		}
	case "bitbucket":
		for _, id := range q.Reviewers {
			reviewers = append(reviewers, fields{"uuid": "{" + strings.Trim(id, "{}") + "}"})
		}
		payload = fields{"title": title, "description": q.Body, "source": fields{"branch": fields{"name": head}}, "destination": fields{"branch": fields{"name": base}}, "draft": q.Draft}
		if len(reviewers) > 0 {
			payload["reviewers"] = reviewers
		}
	case "azure":
		for _, id := range q.Reviewers {
			reviewers = append(reviewers, fields{"id": id})
		}
		payload = fields{"title": title, "description": q.Body, "sourceRefName": "refs/heads/" + head, "targetRefName": "refs/heads/" + base, "isDraft": q.Draft}
		if len(reviewers) > 0 {
			payload["reviewers"] = reviewers
		}
	default:
		return Result{}, unsupported
	}
	var response struct{ Number, ID, IID, PullRequestID int }
	if err := c.call(ctx, "POST", c.collection, payload, &response); err != nil {
		return Result{}, err
	}
	n := response.Number
	switch c.Provider {
	case "gitlab":
		n = response.IID
	case "bitbucket":
		n = response.ID
	case "azure":
		n = response.PullRequestID
	}
	if n <= 0 {
		return Result{}, errors.New("服务未返回编号，请刷新分支确认创建结果")
	}
	result := Result{Created: n}
	if (c.Provider == "github" || c.Provider == "gitea") && len(q.Reviewers) > 0 {
		if err := c.call(ctx, "POST", c.pull(n)+"/requested_reviewers", fields{"reviewers": q.Reviewers}, nil); err != nil {
			return result, fmt.Errorf("已创建 #%d，但邀请审阅人失败：%w", n, err)
		}
	}
	return result, nil
}

func (c *client) mutate(ctx context.Context, q Request) error {
	p, cm := q.PR, q.Comment
	path := c.pull(p.Number)
	post := func(sub string, data fields) error { return c.call(ctx, "POST", path+sub, data, nil) }
	put := func(sub string, data fields) error { return c.call(ctx, "PUT", path+sub, data, nil) }
	patch := func(sub string, data fields) error { return c.call(ctx, "PATCH", path+sub, data, nil) }
	resolve := q.Action == "resolve"
	state := func(yes, no string) string {
		if q.Action == "close" {
			return yes
		}
		return no
	}
	switch c.Provider {
	case "github", "gitea":
		switch q.Action {
		case "comment":
			return c.call(ctx, "POST", fmt.Sprintf("/issues/%d/comments", p.Number), fields{"body": q.Body}, nil)
		case "approve", "changes":
			event := "APPROVE"
			if q.Action == "changes" {
				event = "REQUEST_CHANGES"
			}
			return post("/reviews", fields{"body": q.Body, "event": event, "commit_id": p.Head})
		case "close", "reopen":
			return patch("", fields{"state": state("closed", "open")})
		case "merge":
			if c.Provider == "gitea" {
				return post("/merge", fields{"Do": q.Method, "head_commit_id": p.Head})
			}
			var answer struct {
				Merged  bool
				Message string
			}
			if err := c.call(ctx, "PUT", path+"/merge", fields{"merge_method": q.Method, "sha": p.Head}, &answer); err != nil {
				return err
			}
			if !answer.Merged {
				return fmt.Errorf("未能合并：%s", answer.Message)
			}
			return nil
		}
		if c.Provider != "github" {
			return unsupported
		}
		switch q.Action {
		case "reply":
			if !jobID.MatchString(cm.Root) {
				return unsupported
			}
			return post("/comments/"+cm.Root+"/replies", fields{"body": q.Body})
		case "resolve", "unresolve":
			name := "unresolveReviewThread"
			if resolve {
				name = "resolveReviewThread"
			}
			return c.call(ctx, "POST", "graphql", fields{"query": "mutation($id:ID!){" + name + "(input:{threadId:$id}){thread{isResolved}}}", "variables": fields{"id": cm.Thread}}, nil)
		case "auto", "cancelAuto":
			query := "mutation($id:ID!){disablePullRequestAutoMerge(input:{pullRequestId:$id}){clientMutationId}}"
			vars := fields{"id": p.NodeID}
			if q.Action == "auto" {
				query = "mutation($id:ID!,$method:PullRequestMergeMethod!,$head:GitObjectID!){enablePullRequestAutoMerge(input:{pullRequestId:$id,mergeMethod:$method,expectedHeadOid:$head}){clientMutationId}}"
				vars["method"], vars["head"] = strings.ToUpper(q.Method), p.Head
			}
			return c.call(ctx, "POST", "graphql", fields{"query": query, "variables": vars}, nil)
		case "ready":
			return c.call(ctx, "POST", "graphql", fields{"query": "mutation($id:ID!){markPullRequestReadyForReview(input:{pullRequestId:$id}){clientMutationId}}", "variables": fields{"id": p.NodeID}}, nil)
		}
	case "gitlab":
		switch q.Action {
		case "comment":
			return post("/notes", fields{"body": q.Body})
		case "reply":
			return post("/discussions/"+cm.Thread+"/notes", fields{"body": q.Body})
		case "resolve", "unresolve":
			return put("/discussions/"+cm.Thread, fields{"resolved": resolve})
		case "approve":
			return post("/approve", fields{"sha": p.Head})
		case "close", "reopen":
			return put("", fields{"state_event": q.Action})
		case "merge", "auto":
			return put("/merge", fields{"sha": p.Head, "squash": q.Method == "squash", "auto_merge": q.Action == "auto"})
		case "cancelAuto":
			return post("/cancel_merge_when_pipeline_succeeds", nil)
		}
	case "bitbucket":
		switch q.Action {
		case "comment", "reply":
			data := fields{"content": fields{"raw": q.Body}}
			if q.Action == "reply" {
				id, _ := strconv.Atoi(cm.Thread)
				data["parent"] = fields{"id": id}
			}
			return post("/comments", data)
		case "resolve", "unresolve":
			method := "DELETE"
			if resolve {
				method = "POST"
			}
			return c.call(ctx, method, path+"/comments/"+cm.Thread+"/resolve", nil, nil)
		case "approve":
			return post("/approve", nil)
		case "close":
			return post("/decline", nil)
		case "merge":
			// This endpoint has no expected-head argument. Narrow the race by
			// checking the source commit and destination again before merging.
			var fresh hostedPull
			if err := c.get(ctx, path, &fresh); err != nil {
				return err
			}
			current := c.mapPull(fresh)
			if current.Number != p.Number || current.Head != p.Head || current.Base != p.Base || current.Draft || current.State != "open" {
				return errors.New("请求已变化，请刷新后重新确认")
			}
			strategy := map[string]string{"merge": "merge_commit", "squash": "squash", "fast_forward": "fast_forward"}[q.Method]
			return post("/merge", fields{"merge_strategy": strategy, "close_source_branch": false})
		}
	case "azure":
		switch q.Action {
		case "comment":
			return post("/threads", fields{"comments": []fields{{"content": q.Body, "commentType": 1, "parentCommentId": 0}}, "status": 1})
		case "reply":
			root, _ := strconv.Atoi(cm.Root)
			return post("/threads/"+cm.Thread+"/comments", fields{"content": q.Body, "parentCommentId": root, "commentType": 1})
		case "resolve", "unresolve":
			status := 1
			if resolve {
				status = 2
			}
			return patch("/threads/"+cm.Thread, fields{"status": status})
		case "close", "reopen":
			return patch("", fields{"status": state("abandoned", "active")})
		case "ready":
			return patch("", fields{"isDraft": false})
		case "cancelAuto":
			return patch("", fields{"autoCompleteSetBy": nil})
		case "merge", "auto", "approve", "changes":
			data := fields{"lastMergeSourceCommit": fields{"commitId": p.Head}, "completionOptions": fields{"mergeStrategy": map[string]string{"merge": "noFastForward", "rebase": "rebase", "squash": "squash"}[q.Method], "deleteSourceBranch": false}}
			if q.Action == "merge" {
				data["status"] = "completed"
				return patch("", data)
			}
			var identity struct{ AuthenticatedUser struct{ ID string } }
			if err := c.get(ctx, "/_apis/connectionData", &identity); err != nil {
				return err
			}
			id := identity.AuthenticatedUser.ID
			if !safeID.MatchString(id) {
				return errors.New("无法识别 Azure 用户")
			}
			if q.Action == "auto" {
				data["autoCompleteSetBy"] = fields{"id": id}
				return patch("", data)
			}
			vote := 10
			if q.Action == "changes" {
				vote = -5
			}
			return put("/reviewers/"+url.PathEscape(id), fields{"vote": vote})
		}
	}
	return unsupported
}

func (c *client) job(ctx context.Context, q Request) (Result, error) {
	var out Result
	job := q.Check.Job
	if !jobID.MatchString(job) || !slices.Contains(q.PR.Checks, q.Check) {
		return out, errors.New("找不到检查任务")
	}
	switch c.Provider {
	case "github":
		endpoint := "/actions/jobs/" + job + "/rerun"
		args := []string{"run", "view", "--repo", c.Web, "--log-failed"}
		if q.Check.Workflow {
			endpoint = "/actions/runs/" + job + "/rerun-failed-jobs"
			args = append(args, job)
		} else {
			args = append(args, "--job", job)
		}
		if q.Action == "rerun" {
			return out, c.call(ctx, "POST", endpoint, nil, nil)
		}
		if c.gh == "" {
			return out, errNoCLI
		}
		log, e := runGH(ctx, c.gh, c.env, c.dir, args...)
		if e != nil {
			return out, e
		}
		out.Log = log
	case "gitlab":
		if q.Action == "rerun" {
			return out, c.call(ctx, "POST", "/jobs/"+job+"/retry", nil, nil)
		}
		if e := c.get(ctx, "/jobs/"+job+"/trace", &out.Log); e != nil {
			return out, e
		}
	default:
		return out, unsupported
	}
	if len(out.Log) > 32000 {
		out.Log = "…（仅显示末尾）\n" + strings.ToValidUTF8(out.Log[len(out.Log)-32000:], "")
	}
	if strings.TrimSpace(out.Log) == "" {
		return out, errors.New("没有可读的失败日志")
	}
	return out, nil
}
