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
	Person                            Person
	Item                              Item
	// Target is the repository a new request goes to, by its page: origin
	// when empty, else one origin was forked from. Maintainers lets the people
	// there push to its branch.
	Target      string
	Maintainers bool
	Label       Label
	Spot        Spot
}

// Item is a commit or a file of a pull request. A file whose forge gives no
// diff has Old and New instead, what the "file" action reads its diff from.
// OldPath is the name a renamed file had.
type Item struct{ Label, Detail, Path, OldPath, Old, New string }
type Result struct {
	Created int
	URL     string // of the request created
	Items   []Item
	People  []Person
	Log     string
	Note    string
	More    bool

	Targets  []Target
	Branches []string
	Labels   []Label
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
		return c.create(ctx, o, q)
	}
	if q.Action == "targets" {
		return c.targets(ctx, o)
	}
	if q.PR == nil && (q.Action == "people" || q.Action == "branches") { // for a request yet to be made
		d, _, err := c.toward(ctx, o, q.Target)
		if err != nil {
			return Result{}, err
		}
		if q.Action == "branches" {
			return d.branches(ctx)
		}
		found, err := d.people(ctx, q.Title)
		return Result{People: found}, err
	}
	p := q.PR
	if p == nil || p.Number < 1 || p.Number != NumberOf(p.URL) || repo.Provider != p.Forge {
		return Result{}, errors.New("此请求与当前 origin 不匹配")
	}
	if c, err = c.at(ctx, p.URL, o); err != nil {
		return Result{}, err
	}
	switch q.Action {
	case "people":
		found, err := c.people(ctx, q.Title)
		return Result{People: found}, err
	case "invite", "uninvite":
		if p.State != "open" {
			return Result{}, errors.New("只能调整开放中的请求的审阅人")
		}
		return Result{}, c.invite(ctx, p, q.Person, q.Action == "invite")
	case "branches":
		return c.branches(ctx)
	case "labels":
		return c.labels(ctx)
	case "label", "unlabel":
		return Result{}, c.setLabel(ctx, p, q.Label, q.Action == "label")
	case "edit":
		return Result{}, c.edit(ctx, q)
	case "ready", "draft":
		return Result{}, c.setDraft(ctx, p, q.Action == "draft")
	case "lineComment":
		return Result{}, c.lineComment(ctx, q)
	case "file":
		if c.Provider != "azure" {
			return Result{}, unsupported
		}
		patch, err := c.azureDiff(ctx, q.Item)
		return Result{Log: patch}, err
	case "files", "commits":
		return c.list(ctx, q)
	case "log", "rerun":
		return c.job(ctx, q)
	case "comment", "reply", "changes":
		if strings.TrimSpace(q.Body) == "" && (q.Action != "changes" || c.Provider == "github" || c.Provider == Gitea) {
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

func (c *client) create(ctx context.Context, o Options, q Request) (Result, error) {
	title, base, head := strings.TrimSpace(q.Title), strings.TrimSpace(q.Base), q.Repo.Branch
	if title == "" || head == "" || base == "" {
		return Result{}, errors.New("请填写标题和目标分支")
	}
	d, from, err := c.toward(ctx, o, q.Target)
	if err != nil {
		return Result{}, err
	}
	if from == nil && base == head {
		return Result{}, errors.New("请选择不同的源分支和目标分支")
	}
	if err := checkPeople(c.Provider, q.Reviewers); err != nil {
		return Result{}, err
	}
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
		if len(q.Reviewers) > 0 {
			payload["reviewer_ids"] = gitlabPeople(q.Reviewers)
		}
	case "bitbucket":
		payload = fields{"title": title, "description": q.Body, "source": fields{"branch": fields{"name": head}}, "destination": fields{"branch": fields{"name": base}}, "draft": q.Draft}
		if len(q.Reviewers) > 0 {
			payload["reviewers"] = bitbucketPeople(q.Reviewers)
		}
	case "azure":
		var reviewers []fields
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
	via := c
	if from != nil {
		if via, err = c.crossing(ctx, d, from, payload, q); err != nil {
			return Result{}, err
		}
	}
	var response struct{ Number, ID, IID, PullRequestID int }
	if err := via.call(ctx, "POST", via.collection, payload, &response); err != nil {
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
	result := Result{Created: n, URL: d.Link(n)}
	if (c.Provider == "github" || c.Provider == "gitea") && len(q.Reviewers) > 0 {
		if err := d.call(ctx, "POST", d.pull(n)+"/requested_reviewers", reviewerFields(q.Reviewers), nil); err != nil {
			return result, fmt.Errorf("已创建 #%d，但邀请审阅人失败：%w", n, err)
		}
	}
	return result, nil
}

func (c *client) mutate(ctx context.Context, q Request) error {
	// These take a verdict without words: the words go as a comment.
	if (q.Action == "approve" || q.Action == "changes") && strings.TrimSpace(q.Body) != "" && (c.Provider == "gitlab" || c.Provider == "bitbucket" || c.Provider == "azure") {
		words := q
		words.Action, q.Body = "comment", ""
		if err := c.mutate(ctx, q); err != nil {
			return err
		}
		if err := c.mutate(ctx, words); err != nil {
			return fmt.Errorf("评审结论已提交，但意见没有发出：%w", err)
		}
		return nil
	}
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
			if c.Provider == Gitea {
				event = "APPROVED"
			}
			if q.Action == "changes" {
				event = "REQUEST_CHANGES"
			}
			var answer struct{ State string }
			if err := c.call(ctx, "POST", path+"/reviews", fields{"body": q.Body, "event": event, "commit_id": p.Head}, &answer); err != nil {
				return err
			}
			// Gitea keeps a verdict it does not know as an unsubmitted draft.
			if c.Provider == Gitea && answer.State != event {
				return fmt.Errorf("Gitea 没有记下这次评审（状态为 %s），请在浏览器里核对", first(answer.State, "空"))
			}
			return nil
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
		if c.Provider == Gitea {
			return c.giteaAction(ctx, q)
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
		case "changes":
			return c.gitlabChanges(ctx, p)
		case "merge", "auto":
			data := fields{"sha": p.Head, "squash": q.Method == "squash"}
			if q.Action == "auto" {
				// Before 17.11 only the second name is known, and a server
				// that knows neither would merge at once.
				data["auto_merge"], data["merge_when_pipeline_succeeds"] = true, true
			}
			return put("/merge", data)
		case "cancelAuto":
			// Refused with a success status: the answer says so.
			var answer struct{ Status, Message string }
			if err := c.call(ctx, "POST", path+"/cancel_merge_when_pipeline_succeeds", nil, &answer); err != nil {
				return err
			}
			if answer.Status == "error" {
				return fmt.Errorf("没能取消自动合并：%s", answer.Message)
			}
			return nil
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
		case "changes":
			return post("/request-changes", nil)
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
		case "cancelAuto":
			return patch("", fields{"autoCompleteSetBy": fields{"id": nobody}})
		case "merge", "auto", "approve", "changes":
			data := fields{"lastMergeSourceCommit": fields{"commitId": p.Head}, "completionOptions": fields{"mergeStrategy": map[string]string{"merge": "noFastForward", "rebase": "rebase", "squash": "squash"}[q.Method], "deleteSourceBranch": false}}
			if q.Action == "merge" {
				data["status"] = "completed"
				return patch("", data)
			}
			var identity struct{ AuthenticatedUser struct{ ID string } }
			if err := c.get(ctx, c.root+"/"+c.organization()+"/_apis/connectionData", &identity); err != nil {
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
