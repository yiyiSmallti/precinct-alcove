package issues

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Digest is a short read of a repository for a bot's patrol: what is open,
// and how the checks of each open pull request went. It only reads.
type Digest struct {
	Repo   string
	Pulls  []DigestPull
	Issues []DigestIssue
}

type DigestPull struct {
	Number      int
	Title, User string
	URL         string
	Draft       bool
	Updated     time.Time
	// Checks counts the check runs of its head: failed, running, passed.
	Failed, Running, Passed int
	// FailedNames are the checks that failed, a few of them.
	FailedNames []string
}

type DigestIssue struct {
	Number      int
	Title, User string
	URL         string
	Updated     time.Time
	Comments    int
}

const (
	digestPulls  = 10
	digestIssues = 10
	digestChecks = 5 // pull requests whose checks are read
)

// Digest reads the repository of the source, or target when given.
func (g *GitHubClient) Digest(ctx context.Context, target string) (Digest, error) {
	target = g.resolveTarget(target)
	owner, repo, ok := splitOwnerRepo(target)
	if !ok {
		return Digest{}, fmt.Errorf("仓库要写成 owner/repo，现在是「%s」", target)
	}
	hdrs, err := g.headers(ctx)
	if err != nil {
		return Digest{}, err
	}
	base := g.apiBase() + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	d := Digest{Repo: owner + "/" + repo}
	var pulls []struct {
		Number  int       `json:"number"`
		Title   string    `json:"title"`
		URL     string    `json:"html_url"`
		Draft   bool      `json:"draft"`
		Updated time.Time `json:"updated_at"`
		User    ghUser    `json:"user"`
		Head    struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if _, err = doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, fmt.Sprintf("%s/pulls?state=open&sort=updated&direction=desc&per_page=%d", base, digestPulls), hdrs, nil, &pulls); err != nil {
		return d, err
	}
	for i, p := range pulls {
		v := DigestPull{Number: p.Number, Title: p.Title, User: p.User.Login, URL: p.URL, Draft: p.Draft, Updated: p.Updated}
		if i < digestChecks && p.Head.SHA != "" {
			var runs struct {
				Runs []struct {
					Name       string `json:"name"`
					Status     string `json:"status"`
					Conclusion string `json:"conclusion"`
				} `json:"check_runs"`
			}
			// A check that cannot be read leaves the counts at zero.
			if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, base+"/commits/"+url.PathEscape(p.Head.SHA)+"/check-runs?per_page=50", hdrs, nil, &runs); err == nil {
				for _, r := range runs.Runs {
					switch {
					case r.Status != "completed":
						v.Running++
					case r.Conclusion == "failure" || r.Conclusion == "timed_out" || r.Conclusion == "cancelled" || r.Conclusion == "action_required":
						v.Failed++
						if len(v.FailedNames) < 5 {
							v.FailedNames = append(v.FailedNames, r.Name)
						}
					default:
						v.Passed++
					}
				}
			}
		}
		d.Pulls = append(d.Pulls, v)
	}
	var list []struct {
		Number   int       `json:"number"`
		Title    string    `json:"title"`
		URL      string    `json:"html_url"`
		Updated  time.Time `json:"updated_at"`
		Comments int       `json:"comments"`
		User     ghUser    `json:"user"`
		Pull     any       `json:"pull_request"`
	}
	if _, err = doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, fmt.Sprintf("%s/issues?state=open&sort=updated&direction=desc&per_page=%d", base, digestIssues*2), hdrs, nil, &list); err != nil {
		return d, err
	}
	for _, v := range list {
		if v.Pull != nil || len(d.Issues) >= digestIssues {
			continue
		}
		d.Issues = append(d.Issues, DigestIssue{Number: v.Number, Title: v.Title, User: v.User.Login, URL: v.URL, Updated: v.Updated, Comments: v.Comments})
	}
	return d, nil
}

// Text is the digest as lines for a model to read.
func (d Digest) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "仓库 %s\n", d.Repo)
	if len(d.Pulls) == 0 {
		b.WriteString("没有打开的 PR\n")
	}
	for _, p := range d.Pulls {
		state := ""
		if p.Draft {
			state = "草稿 · "
		}
		checks := ""
		switch {
		case p.Failed > 0:
			checks = fmt.Sprintf(" · CI 失败 %d 项（%s）", p.Failed, strings.Join(p.FailedNames, "、"))
		case p.Running > 0:
			checks = fmt.Sprintf(" · CI 进行中 %d 项", p.Running)
		case p.Passed > 0:
			checks = " · CI 通过"
		}
		fmt.Fprintf(&b, "PR #%d %s · %s%s · 更新于 %s%s · %s\n", p.Number, oneLine(p.Title), state, p.User, p.Updated.Local().Format(time.DateTime), checks, p.URL)
	}
	if len(d.Issues) == 0 {
		b.WriteString("没有打开的 Issue\n")
	}
	for _, v := range d.Issues {
		fmt.Fprintf(&b, "Issue #%d %s · %s · %d 条评论 · 更新于 %s · %s\n", v.Number, oneLine(v.Title), v.User, v.Comments, v.Updated.Local().Format(time.DateTime), v.URL)
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
