package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const ghFields = "number,title,url,state,isDraft,mergeable,reviewDecision,headRefName,baseRefName,headRefOid,mergedAt,closedAt,statusCheckRollup,comments,reviews"

// githubLookup reads the pull request through gh, as the user's agent
// opens it.
func githubLookup(ctx context.Context, dir, branch, known string, o Options) (*PR, error) {
	gh, env := "", []string(nil)
	if o.GitHubCLI != nil {
		gh, env = o.GitHubCLI(ctx)
	}
	if gh == "" {
		if known == "" {
			return nil, nil // nothing to read with, nor a pull request known
		}
		return nil, errNoCLI
	}
	target := known
	if target == "" {
		target = branch
	}
	raw, err := runGH(ctx, gh, env, dir, "pr", "view", target, "--json", ghFields)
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
	// Review comments on lines of the diff are not in pr view's reviews.
	inline, err := runGH(ctx, gh, env, dir, "api", "--paginate", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments", out.Number))
	if err != nil {
		return nil, fmt.Errorf("gh api pulls/%d/comments：%w", out.Number, err)
	}
	dec := json.NewDecoder(strings.NewReader(inline))
	for dec.More() {
		var page []struct {
			ID        int64  `json:"id"`
			Path      string `json:"path"`
			Line      int    `json:"line"`
			Body      string `json:"body"`
			CreatedAt string `json:"created_at"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := dec.Decode(&page); err != nil {
			return nil, fmt.Errorf("gh api pulls/comments 答的不是 JSON：%w", err)
		}
		for _, c := range page {
			if strings.TrimSpace(c.Body) == "" {
				continue
			}
			path := c.Path
			if path != "" && c.Line > 0 {
				path = fmt.Sprintf("%s:%d", c.Path, c.Line)
			}
			out.Comments = append(out.Comments, Comment{ID: "rc" + strconv.FormatInt(c.ID, 10), Author: c.User.Login, Body: c.Body, Path: path, At: parseTime(c.CreatedAt)})
		}
	}
	sortComments(out.Comments)
	return out, nil
}

func parseGHView(raw []byte) (*PR, error) {
	var v struct {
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
		out.Checks = append(out.Checks, Check{Name: name, State: ghCheck(c.Status, c.Conclusion, c.State), URL: link})
	}
	for _, c := range v.Comments {
		if strings.TrimSpace(c.Body) != "" {
			out.Comments = append(out.Comments, Comment{ID: c.ID, Author: c.Author.Login, Body: c.Body, At: parseTime(c.CreatedAt)})
		}
	}
	for _, r := range v.Reviews {
		verdict := ""
		switch strings.ToUpper(r.State) {
		case "APPROVED":
			verdict = "approved"
		case "CHANGES_REQUESTED":
			verdict = "changes_requested"
		}
		if strings.TrimSpace(r.Body) != "" || verdict != "" {
			out.Comments = append(out.Comments, Comment{ID: r.ID, Author: r.Author.Login, Body: r.Body, Review: verdict, At: parseTime(r.SubmittedAt)})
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
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
