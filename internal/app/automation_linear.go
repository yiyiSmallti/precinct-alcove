package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

var linearEndpoint = "https://api.linear.app/graphql"

// linearPages bounds one poll, at 25 issues a page.
const linearPages = 40

// since is where a poll starts reading a source that can be asked for what
// changed: some way back, as Polled is not saved every time and the source's
// clock is not this one's. What is read twice is told by its key.
func (cur autoCursor) since() time.Time {
	if t := cur.Polled.Add(-10 * time.Minute); t.After(cur.Last) {
		return t
	}
	return cur.Last
}

type linearRef struct{ ID, Name string }

type linearIssue struct {
	ID, Identifier, Title, Description, URL string
	CreatedAt                               time.Time
	Creator, Assignee, State, Project       linearRef
	Team                                    struct{ Key string }
	History                                 struct {
		Nodes []struct {
			ID                       string
			CreatedAt                time.Time
			Actor                    linearRef
			FromAssignee, ToAssignee linearRef
			FromState, ToState       linearRef
		}
		PageInfo struct{ HasNextPage bool }
	}
}

const linearIssueFields = `id identifier createdAt title description url project { id name } team { key } creator { id name } assignee { id name } state { id name }`

// An issue's changes come from its history, which says when each was made and
// by whom. Comparing snapshots cannot tell: an issue that was not in the last
// one may have moved long ago or just now.
const linearIssues = `query Automation($team: String!, $since: DateTimeOrDuration!, $after: String) { viewer { id } issues(first: 25, after: $after, orderBy: updatedAt, filter: {team: {key: {eq: $team}}, updatedAt: {gte: $since}}) { pageInfo { hasNextPage endCursor } nodes { ` + linearIssueFields + ` history(first: 10) { pageInfo { hasNextPage } nodes { id createdAt actor { id name } fromAssignee { id name } toAssignee { id name } fromState { id name } toState { id name } } } } } }`
const linearCreated = `query Automation($team: String!, $since: DateTimeOrDuration!, $after: String) { viewer { id } issues(first: 25, after: $after, orderBy: createdAt, filter: {team: {key: {eq: $team}}, createdAt: {gte: $since}}) { pageInfo { hasNextPage endCursor } nodes { ` + linearIssueFields + ` } } }`

// Linear itself decides what is a mention, in an issue's description or in a
// comment, and notifies the person: their notifications are the mentions.
const linearMentions = `query Automation($since: DateTimeOrDuration!, $after: String) { viewer { id } notifications(first: 25, after: $after, includeArchived: true, filter: {createdAt: {gte: $since}}) { pageInfo { hasNextPage endCursor } nodes { id type createdAt actor { id name } ... on IssueNotification { issue { ` + linearIssueFields + ` } comment { body url } } } } }`

type linearPageInfo struct {
	HasNextPage bool
	EndCursor   string
}

type linearData struct {
	Viewer linearRef
	Issues struct {
		PageInfo linearPageInfo
		Nodes    []linearIssue
	}
	Notifications struct {
		PageInfo linearPageInfo
		Nodes    []struct {
			ID, Type  string
			CreatedAt time.Time
			Actor     linearRef
			Issue     linearIssue
			Comment   struct{ Body, URL string }
		}
	}
}

func linearQuery(ctx context.Context, endpoint, key, query string, vars map[string]any) (linearData, error) {
	var resp struct {
		Errors []json.RawMessage
		Data   linearData
	}
	b, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return resp.Data, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", key)
	res, err := autoHTTP.Do(req)
	if err != nil {
		return resp.Data, errors.New("无法连接 Linear")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&resp) != nil || len(resp.Errors) > 0 || resp.Data.Viewer.ID == "" {
		return resp.Data, errors.New("Linear 查询失败，请检查令牌和团队权限")
	}
	return resp.Data, nil
}

func linearEvents(ctx context.Context, r localRule, key string, since time.Time, endpoint string) ([]autoEvent, error) {
	query, vars := linearIssues, map[string]any{"team": r.Place, "since": since.UTC().Format(time.RFC3339)}
	switch r.Event {
	case "linear.issue_created":
		query = linearCreated
	case "linear.mentioned":
		query = linearMentions
		delete(vars, "team")
	}
	var events []autoEvent
	for range linearPages {
		data, err := linearQuery(ctx, endpoint, key, query, vars)
		if err != nil {
			return nil, err
		}
		for _, issue := range data.Issues.Nodes {
			if r.inProject(issue) {
				events = append(events, issue.events(r.Event, data.Viewer.ID)...)
			}
		}
		for _, n := range data.Notifications.Nodes {
			if n.Type != "issueMention" && n.Type != "issueCommentMention" || !strings.EqualFold(n.Issue.Team.Key, r.Place) || !r.inProject(n.Issue) {
				continue
			}
			e := n.Issue.event()
			e.Key, e.At, e.Actor = n.ID, n.CreatedAt, n.Actor.Name
			e.Self = n.Actor.ID != "" && n.Actor.ID == data.Viewer.ID
			if n.Comment.Body != "" {
				e.Text = n.Issue.Title + " " + n.Comment.Body
			}
			if n.Comment.URL != "" {
				e.URL = n.Comment.URL
			}
			events = append(events, e)
		}
		page := data.Issues.PageInfo
		if r.Event == "linear.mentioned" {
			page = data.Notifications.PageInfo
		}
		if !page.HasNextPage || page.EndCursor == "" {
			break
		}
		vars["after"] = page.EndCursor
	}
	return events, nil
}

func (r localRule) inProject(issue linearIssue) bool {
	return r.Project == "" || slices.ContainsFunc(strings.Split(r.Project, ","), func(name string) bool {
		name = strings.TrimSpace(name)
		return strings.EqualFold(name, issue.Project.Name) || strings.EqualFold(name, issue.Project.ID)
	})
}

func (issue linearIssue) event() autoEvent {
	return autoEvent{Key: issue.ID, Version: "1", Actor: issue.Creator.Name, Text: issue.Title + " " + issue.Description, Subject: issue.Identifier, URL: issue.URL, At: issue.CreatedAt}
}

func (issue linearIssue) events(kind, me string) []autoEvent {
	self := func(id string) bool { return id != "" && id == me }
	if kind == "linear.issue_created" {
		e := issue.event()
		e.Self = self(issue.Creator.ID)
		return []autoEvent{e}
	}
	var out []autoEvent
	reassigned := false
	for _, h := range issue.History.Nodes {
		e := issue.event()
		e.Key, e.At, e.Actor, e.Self = h.ID, h.CreatedAt, h.Actor.Name, self(h.Actor.ID)
		reassigned = reassigned || h.FromAssignee.ID != "" || h.ToAssignee.ID != ""
		switch {
		case kind == "linear.issue_moved" && h.FromState.ID != "" && h.ToState.ID != "" && h.FromState.ID != h.ToState.ID:
			// Linear folds quick changes of one person into one entry.
			e.Version, e.Text = h.ToState.ID, h.ToState.Name+" "+e.Text
		case kind == "linear.assigned" && h.ToAssignee.ID == me && h.FromAssignee.ID != me:
			e.Version = h.ToAssignee.ID
		default:
			continue
		}
		out = append(out, e)
	}
	// Assigned as it was created: no entry says so.
	if kind == "linear.assigned" && issue.Assignee.ID == me && !reassigned && !issue.History.PageInfo.HasNextPage {
		e := issue.event()
		e.Key = "created:" + e.Key
		e.Self = self(issue.Creator.ID)
		if e.Actor == "" {
			e.Actor = issue.Assignee.Name
		}
		out = append(out, e)
	}
	return out
}
