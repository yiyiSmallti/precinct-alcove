package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type ghQuery func(context.Context, ...string) ([]byte, error)

// Use the same credentials and CLI as the session PR panel. Launch hooks
// are resolved once for a poll, even when it takes several API calls.
func (a *App) autoGitHub(ctx context.Context, ws string) ghQuery {
	var bin, dir string
	var env []string
	if w, err := a.autoFolder(ws); err == nil {
		dir = w.Dir
		bin, env = a.delivery.githubCLI(ctx, w, &worktree.Info{})
	}
	if bin == "" {
		bin = userGH(ctx)
	}
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if bin == "" {
			return nil, errors.New("未找到 GitHub CLI，请安装 gh")
		}
		out, err := runCLI(ctx, bin, append(env, "GH_NO_UPDATE_NOTIFIER=1"), dir, args...)
		if err != nil {
			return nil, errors.New("GitHub 轮询失败，请检查 gh 登录状态和仓库权限")
		}
		return []byte(out), nil
	}
}

type githubItem struct {
	ID                                   int64
	Number                               int
	Title, Body, Name, State, Conclusion string
	HTML                                 string    `json:"html_url"`
	Issue                                string    `json:"issue_url"`
	Pull                                 string    `json:"pull_request_url"`
	Created                              time.Time `json:"created_at"`
	Updated                              time.Time `json:"updated_at"`
	User, Actor                          struct{ Login string }
	PullRequest                          json.RawMessage        `json:"pull_request"`
	PullRequests                         []struct{ Number int } `json:"pull_requests"`
	Commit                               struct{ SHA string }
	Attempt                              int `json:"run_attempt"`
}

func githubEvents(ctx context.Context, r localRule, gh ghQuery) ([]autoEvent, error) {
	if r.Event == "github.review" || r.Event == "github.watch" {
		return prEvents(ctx, r, gh)
	}
	endpoints := map[string][]string{
		"github.pr_opened":    {"pulls?state=all&sort=created&direction=desc&per_page=100"},
		"github.issue_opened": {"issues?state=all&sort=created&direction=desc&per_page=100"},
		"github.comment":      {"issues/comments?sort=created&direction=desc&per_page=100", "pulls/comments?sort=created&direction=desc&per_page=100"},
		"github.tag":          {"tags?per_page=100"},
		"github.ci_failed":    {"actions/runs?status=failure&per_page=100"},
	}
	var out []autoEvent
	for _, ep := range endpoints[r.Event] {
		data, err := gh(ctx, "api", "repos/"+r.Place+"/"+ep)
		if err != nil {
			return nil, err
		}
		var list []githubItem
		if r.Event == "github.ci_failed" {
			var res struct {
				Runs []githubItem `json:"workflow_runs"`
			}
			err = json.Unmarshal(data, &res)
			list = res.Runs
		} else {
			err = json.Unmarshal(data, &list)
		}
		if err != nil {
			return nil, errors.New("无法读取 GitHub 事件")
		}
		for _, x := range list {
			e := autoEvent{Key: ep + fmt.Sprint(x.ID), Version: "1", Actor: x.User.Login, Subject: strconv.Itoa(x.Number), Text: strings.TrimSpace(x.Title + " " + x.Body), URL: x.HTML, At: x.Created}
			switch r.Event {
			case "github.issue_opened":
				if len(x.PullRequest) > 0 {
					continue
				}
			case "github.tag":
				e.Key, e.Version, e.Subject, e.Text = x.Name, x.Commit.SHA, x.Name, x.Name+" "+x.Commit.SHA
			case "github.comment":
				e.Subject = path.Base(x.Issue + x.Pull)
			case "github.ci_failed":
				if x.Conclusion != "failure" {
					continue
				}
				e.Actor, e.Text, e.At, e.Version = x.Actor.Login, x.Name+" 失败", x.Updated, strconv.Itoa(x.Attempt)
				for _, p := range x.PullRequests {
					e.Subject = strconv.Itoa(p.Number)
					if r.Subject == e.Subject {
						break
					}
				}
			}
			out = append(out, e)
		}
	}
	return out, nil
}

type prActivity struct {
	Number                int
	URL, State, Mergeable string
	Reviews, Comments     []struct {
		ID, Body, State        string
		Author                 struct{ Login string }
		CreatedAt, SubmittedAt time.Time
	}
	StatusCheckRollup []struct{ Name, Status, Conclusion, State, Context, DetailsURL, CompletedAt string }
}

func prEvents(ctx context.Context, r localRule, gh ghQuery) ([]autoEvent, error) {
	fields := "number,url,reviews"
	if r.Event == "github.watch" {
		fields += ",comments,state,mergeable,statusCheckRollup"
	}
	var list []prActivity
	if r.Subject == "" {
		raw, err := gh(ctx, "pr", "list", "-R", r.Place, "--state", "all", "--limit", "50", "--search", "sort:updated-desc", "--json", fields)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &list); err != nil {
			return nil, errors.New("无法读取 PR 列表")
		}
	} else {
		raw, err := gh(ctx, "pr", "view", r.Subject, "-R", r.Place, "--json", fields)
		if err != nil {
			return nil, err
		}
		var pr prActivity
		if err = json.Unmarshal(raw, &pr); err != nil {
			return nil, errors.New("无法读取 PR")
		}
		list = []prActivity{pr}
	}
	var out []autoEvent
	for _, pr := range list {
		n := strconv.Itoa(pr.Number)
		for _, item := range append(pr.Reviews, pr.Comments...) {
			if item.State == "PENDING" {
				continue
			}
			when := item.SubmittedAt
			if when.IsZero() {
				when = item.CreatedAt
			}
			out = append(out, autoEvent{Key: item.ID, Version: item.State, Subject: n, Actor: item.Author.Login, At: when, Text: item.State + " " + item.Body, URL: pr.URL})
		}
		if r.Event != "github.watch" {
			continue
		}
		if pr.State == "MERGED" || pr.State == "CLOSED" || pr.Mergeable == "CONFLICTING" {
			out = append(out, autoEvent{Key: "status", Version: pr.State + pr.Mergeable, Subject: n, Text: pr.State + " " + pr.Mergeable, URL: pr.URL})
		}
		for _, ch := range pr.StatusCheckRollup {
			if ch.Status != "COMPLETED" && (ch.State == "" || ch.State == "PENDING" || ch.State == "EXPECTED") {
				continue
			}
			out = append(out, autoEvent{Key: ch.Name + ch.Context + ch.DetailsURL, Version: ch.Conclusion + ch.State + ch.CompletedAt, Subject: n, Text: "CI " + ch.Name + ch.Context + " " + ch.Conclusion + ch.State, URL: pr.URL})
		}
		raw, err := gh(ctx, "api", "repos/"+r.Place+"/pulls/"+n+"/comments?sort=created&direction=desc&per_page=100")
		if err != nil {
			return nil, err
		}
		var comments []githubItem
		if err = json.Unmarshal(raw, &comments); err != nil {
			return nil, errors.New("无法读取行内评审")
		}
		for _, x := range comments {
			out = append(out, autoEvent{Key: fmt.Sprintf("inline-%d", x.ID), Version: "1", Subject: n, Actor: x.User.Login, Text: x.Body, At: x.Created, URL: x.HTML})
		}
	}
	return out, nil
}

func linearEvents(ctx context.Context, r localRule, key, endpoint string) ([]autoEvent, error) {
	const query = `query Automation($team: String!) { viewer { id } issues(first: 100, orderBy: updatedAt, filter: {team: {key: {eq: $team}}}) { nodes { id identifier createdAt title description url project { id name } creator { name } assignee { id name } state { id name } } } }`
	b, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"team": r.Place}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", key)
	res, err := autoHTTP.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 Linear")
	}
	defer res.Body.Close()
	var resp struct {
		Errors []json.RawMessage
		Data   struct {
			Viewer struct{ ID string }
			Issues struct {
				Nodes []struct {
					ID, Identifier, Title, Description, URL string
					CreatedAt                               time.Time
					Creator, Assignee, State, Project       struct{ ID, Name string }
				}
			}
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&resp) != nil || len(resp.Errors) > 0 || resp.Data.Viewer.ID == "" {
		return nil, errors.New("Linear 查询失败，请检查令牌和团队权限")
	}
	var events []autoEvent
	for _, issue := range resp.Data.Issues.Nodes {
		if r.Project != "" {
			matches := false
			for _, name := range strings.Split(r.Project, ",") {
				name = strings.TrimSpace(name)
				if strings.EqualFold(name, issue.Project.Name) || strings.EqualFold(name, issue.Project.ID) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
		}
		e := autoEvent{Key: issue.ID, Version: "1", Actor: issue.Creator.Name, Text: issue.Title + " " + issue.Description, Subject: issue.Identifier, URL: issue.URL, At: issue.CreatedAt}
		switch r.Event {
		case "linear.issue_moved":
			e.Version = issue.State.ID
			e.Text = issue.State.Name + " " + e.Text
			e.Actor = ""
		case "linear.assigned":
			e.Version = issue.Assignee.ID
			e.Actor = ""
			if issue.Assignee.ID == resp.Data.Viewer.ID {
				e.Actor = issue.Assignee.Name
			}
		}
		events = append(events, e)
	}
	return events, nil
}
