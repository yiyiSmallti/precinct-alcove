package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const ghFields = "id,body,labels,reviewRequests,autoMergeRequest,number,title,url,state,isDraft,mergeable,reviewDecision,headRefName,baseRefName,headRefOid,mergedAt,closedAt,statusCheckRollup,comments,reviews"

// githubLookup reads the pull request through gh, as the user's agent
// opens it.
func (c *client) githubLookup(ctx context.Context, branch, known string) (*PR, error) {
	gh, env, dir := c.gh, c.env, c.dir
	if gh == "" {
		if known == "" {
			return nil, nil // nothing to read with, nor a pull request known
		}
		return nil, errNoCLI
	}
	target := strconv.Itoa(NumberOf(known))
	if known == "" {
		target = branch
	}
	raw, err := runGH(ctx, gh, env, dir, "pr", "view", "--repo", c.Web, "--json", ghFields, "--", target)
	if err != nil {
		if known == "" && strings.Contains(err.Error(), "no pull requests found") {
			return nil, nil
		}
		return nil, fmt.Errorf("gh pr view：%w", err)
	}
	out, err := parseGHView([]byte(raw))
	if err != nil {
		return nil, err
	}
	if err := c.githubThreads(ctx, out); err != nil {
		out.Note = "读取评审讨论失败：" + err.Error()
	}
	sortComments(out.Comments)
	return out, nil
}

func parseGHView(raw []byte) (*PR, error) {
	var v struct {
		ID, Body         string
		AutoMergeRequest *struct{}
		Labels           []struct{ Name string }
		ReviewRequests   []struct{ Login, Slug, Name string }

		Number         int    `json:"number"`
		Title          string `json:"title"`
		URL            string `json:"url"`
		State          string `json:"state"`
		IsDraft        bool   `json:"isDraft"`
		Mergeable      string `json:"mergeable"`
		ReviewDecision string `json:"reviewDecision"`
		HeadRefName    string `json:"headRefName"`
		BaseRefName    string `json:"baseRefName"`
		HeadRefOid     string `json:"headRefOid"`
		MergedAt       string `json:"mergedAt"`
		ClosedAt       string `json:"closedAt"`
		Rollup         []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
			DetailsURL string `json:"detailsUrl"`
			TargetURL  string `json:"targetUrl"`
		} `json:"statusCheckRollup"`
		Comments []struct {
			ID        string `json:"id"`
			Body      string `json:"body"`
			CreatedAt string `json:"createdAt"`
			Author    struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"comments"`
		Reviews []struct {
			ID          string `json:"id"`
			Body        string `json:"body"`
			State       string `json:"state"`
			SubmittedAt string `json:"submittedAt"`
			Author      struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"reviews"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("gh pr view 答的不是 JSON：%w", err)
	}
	out := &PR{Forge: "github", URL: v.URL, Number: v.Number, Title: v.Title, Draft: v.IsDraft, Branch: v.HeadRefName, Base: v.BaseRefName,
		Head: v.HeadRefOid, MergedAt: parseTime(v.MergedAt), ClosedAt: parseTime(v.ClosedAt), Checks: []Check{}, Comments: []Comment{}}
	out.Body, out.Auto, out.NodeID = v.Body, v.AutoMergeRequest != nil, v.ID
	for _, l := range v.Labels {
		out.Labels = append(out.Labels, Label{Name: l.Name})
	}
	for _, u := range v.ReviewRequests {
		id := u.Login
		if id == "" { // a team: org/team
			id = first(u.Slug, u.Name)
			if parts := strings.Split(v.URL, "/"); !strings.Contains(id, "/") && len(parts) > 3 {
				id = parts[3] + "/" + id
			}
		}
		out.review(Person{ID: id, Name: id})
	}
	switch strings.ToUpper(v.State) {
	case "MERGED":
		out.State = "merged"
	case "CLOSED":
		out.State = "closed"
	default:
		out.State = "open"
		switch strings.ToUpper(v.Mergeable) {
		case "MERGEABLE":
			out.Mergeable = "mergeable"
		case "CONFLICTING":
			out.Mergeable = "conflicting"
		}
	}
	switch strings.ToUpper(v.ReviewDecision) {
	case "APPROVED":
		out.Review = "approved"
	case "CHANGES_REQUESTED":
		out.Review = "changes_requested"
	}
	for _, c := range v.Rollup {
		name, link := c.Name, c.DetailsURL
		if name == "" {
			name, link = c.Context, c.TargetURL
		}
		job := ""
		workflow := false
		if m := actionJob.FindStringSubmatch(link); m != nil && strings.HasPrefix(v.URL, m[1]+"/pull/") {
			job = first(m[3], m[2])
			workflow = m[3] == ""
		}
		out.Checks = append(out.Checks, Check{Job: job, Workflow: workflow, Name: name, State: ghCheck(c.Status, c.Conclusion, c.State), URL: link})
	}
	for _, c := range v.Comments {
		if strings.TrimSpace(c.Body) != "" {
			out.Comments = append(out.Comments, Comment{ID: c.ID, Author: c.Author.Login, Body: c.Body, At: parseTime(c.CreatedAt)})
		}
	}
	latest := map[string]string{}
	for _, r := range v.Reviews {
		verdict := ""
		switch strings.ToUpper(r.State) {
		case "APPROVED":
			verdict = "approved"
		case "CHANGES_REQUESTED":
			verdict = "changes_requested"
		}
		if verdict != "" {
			latest[r.Author.Login] = verdict
		}
		if strings.TrimSpace(r.Body) != "" || verdict != "" {
			out.Comments = append(out.Comments, Comment{ID: r.ID, Author: r.Author.Login, Body: r.Body, Review: verdict, At: parseTime(r.SubmittedAt)})
		}
	}
	if v.ReviewDecision == "" {
		for _, decision := range latest {
			out.Review = decision
			if decision == "changes_requested" {
				break
			}
		}
	}
	return out, nil
}

func ghCheck(status, conclusion, state string) string {
	if state != "" { // a commit status context
		switch strings.ToUpper(state) {
		case "SUCCESS":
			return "success"
		case "FAILURE", "ERROR":
			return "failure"
		}
		return "pending"
	}
	if strings.ToUpper(status) != "COMPLETED" {
		return "pending"
	}
	switch strings.ToUpper(conclusion) {
	case "SUCCESS":
		return "success"
	case "SKIPPED", "NEUTRAL":
		return "skipped"
	}
	return "failure"
}

func runGH(ctx context.Context, bin string, env []string, dir string, args ...string) (string, error) {
	return runGHInput(ctx, bin, env, dir, "", args...)
}
func runGHInput(ctx context.Context, bin string, env []string, dir, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GH_HOST=github.com")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

var actionJob = regexp.MustCompile(`^(https://github\.com/[^/]+/[^/]+)/actions/runs/([0-9]+)(?:/job/([0-9]+))?/?(?:[?#].*)?$`)

func (c *client) githubThreads(ctx context.Context, p *PR) error {
	const query = `query($id:ID!, $after:String) {
 node(id:$id){... on PullRequest{
 reviewThreads(first:50,after:$after){pageInfo{hasNextPage endCursor}
 nodes{id isResolved viewerCanResolve viewerCanUnresolve path line
 comments(first:100){nodes{databaseId body createdAt author{login}} totalCount}}}}}}`
	vars := fields{"id": p.NodeID}
	for {
		var v struct {
			Data struct {
				Node struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool
							EndCursor   string
						}
						Nodes []struct {
							ID, Path                                         string
							Line                                             int
							IsResolved, ViewerCanResolve, ViewerCanUnresolve bool
							Comments                                         struct {
								TotalCount int
								Nodes      []struct {
									DatabaseID      int64
									Body, CreatedAt string
									Author          struct{ Login string }
								}
							}
						}
					}
				}
			}
		}
		if err := c.call(ctx, "POST", "graphql", fields{"query": query, "variables": vars}, &v); err != nil {
			return err
		}
		page := v.Data.Node.ReviewThreads
		for _, t := range page.Nodes {
			path := t.Path
			if t.Line > 0 {
				path += ":" + strconv.Itoa(t.Line)
			}
			if t.Comments.TotalCount > len(t.Comments.Nodes) {
				p.Note = "长讨论仅显示前 100 条回复"
			}
			for _, n := range t.Comments.Nodes {
				p.Comments = append(p.Comments, Comment{ID: fmt.Sprint("rc", n.DatabaseID), Thread: t.ID, Root: fmt.Sprint(t.Comments.Nodes[0].DatabaseID), Path: path, Author: n.Author.Login, Body: n.Body, At: parseTime(n.CreatedAt), Resolved: t.IsResolved, Resolvable: t.ViewerCanResolve || t.ViewerCanUnresolve})
			}
		}
		if !page.PageInfo.HasNextPage {
			return nil
		}
		vars["after"] = page.PageInfo.EndCursor
	}
}
