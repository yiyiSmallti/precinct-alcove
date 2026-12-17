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

// A check's job is found again when its log or a rerun is asked for, not on
// each read of the pull request.

var (
	// giteaJob is the page of an Actions job, the address Gitea and Forgejo
	// give its commit status: the repository, then a run and a job, by their
	// number in the repository and the run, or by id on newer servers.
	giteaJob = regexp.MustCompile(`/([^/]+/[^/]+)/actions/runs/([0-9]+)/jobs/([0-9]+)(?:/|$|[?#])`)
	// bitbucketRun is the page of a pipeline, by its build number.
	bitbucketRun = regexp.MustCompile(`^https://bitbucket\.org/([^/]+/[^/]+)/.*\bresults/([0-9]+)(?:/|$|[?#])`)
	// azureRun is the page of a build, by its id.
	azureRun = regexp.MustCompile(`(?i)^(https://.+)/_build/.*[?&]buildId=([0-9]+)`)
)

const logTail = 32000

func (c *client) job(ctx context.Context, q Request) (Result, error) {
	var out Result
	ck := q.Check
	if !safeID.MatchString(ck.Job) || ck.Run != "" && !safeID.MatchString(ck.Run) || !slices.Contains(q.PR.Checks, ck) {
		return out, errors.New("找不到检查任务")
	}
	rerun := q.Action == "rerun"
	var err error
	switch c.Provider {
	case "github":
		out.Log, err = c.githubJob(ctx, ck, rerun)
	case "gitlab":
		path := "/jobs/" + ck.Job
		if ck.Run != "" { // the pipeline ran in the fork the request came from
			path = c.root + "/api/v4/projects/" + ck.Run + path
		}
		if rerun {
			err = c.call(ctx, "POST", path+"/retry", nil, nil)
		} else {
			err = c.get(ctx, path+"/trace", &out.Log)
		}
	case Gitea:
		out.Log, err = c.giteaJob(ctx, q.PR.Head, ck, rerun)
	case "bitbucket":
		out.Log, err = c.bitbucketJob(ctx, q.PR.Head, ck, rerun)
	case "azure":
		out.Log, err = c.azureJob(ctx, ck, rerun)
	default:
		err = unsupported
	}
	if err != nil || rerun {
		return Result{}, err
	}
	if len(out.Log) > logTail {
		out.Log = "…（仅显示末尾）\n" + strings.ToValidUTF8(out.Log[len(out.Log)-logTail:], "")
	}
	if strings.TrimSpace(out.Log) == "" {
		return out, errors.New("没有可读的失败日志")
	}
	return out, nil
}

func (c *client) githubJob(ctx context.Context, ck Check, rerun bool) (string, error) {
	endpoint := "/actions/jobs/" + ck.Job + "/rerun"
	args := []string{"run", "view", "--repo", c.Web, "--log-failed"}
	if ck.Workflow {
		endpoint = "/actions/runs/" + ck.Job + "/rerun-failed-jobs"
		args = append(args, ck.Job)
	} else {
		args = append(args, "--job", ck.Job)
	}
	if rerun {
		return "", c.call(ctx, "POST", endpoint, nil, nil)
	}
	if c.gh == "" {
		return "", errNoCLI
	}
	return runGH(ctx, c.gh, c.env, c.dir, args...)
}

// giteaJob finds the run and job behind the check's page, whose numbers are
// not the ids the API takes on every version.
func (c *client) giteaJob(ctx context.Context, head string, ck Check, rerun bool) (string, error) {
	version, err := c.giteaVersion(ctx)
	if err != nil {
		return "", err
	}
	old := func(err error) error {
		if missing(err) {
			return fmt.Errorf("Gitea %s 没有开放这项接口，或者你没有权限；请在浏览器里打开这项检查", version)
		}
		return err
	}
	var runs struct {
		Runs []struct {
			ID   int64
			Page string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if err := c.get(ctx, "/actions/runs?limit=50&head_sha="+url.QueryEscape(head), &runs); err != nil {
		return "", old(err)
	}
	var run int64
	for _, r := range runs.Runs {
		if strings.HasSuffix(strings.TrimSuffix(r.Page, "/"), "/actions/runs/"+ck.Run) {
			run = r.ID
		}
	}
	if run == 0 {
		return "", errors.New("在这个提交的运行记录里找不到这项检查，请刷新后重试")
	}
	type job struct {
		ID   int64
		Page string `json:"html_url"`
	}
	// Gitea wraps the list, Forgejo answers it as it is.
	var raw string
	if err := c.get(ctx, fmt.Sprintf("/actions/runs/%d/jobs?limit=50", run), &raw); err != nil {
		return "", old(err)
	}
	var jobs []job
	if json.Unmarshal([]byte(raw), &jobs) != nil {
		var wrapped struct{ Jobs []job }
		if err := json.Unmarshal([]byte(raw), &wrapped); err != nil {
			return "", fmt.Errorf("Gitea 返回数据无效：%w", err)
		}
		jobs = wrapped.Jobs
	}
	var id int64
	for _, j := range jobs {
		if m := giteaJob.FindStringSubmatch(j.Page); m != nil && m[2] == ck.Run && m[3] == ck.Job {
			id = j.ID
		}
	}
	if id == 0 {
		return "", errors.New("在这次运行里找不到这项检查，请刷新后重试")
	}
	if !rerun {
		var log string
		err := c.get(ctx, fmt.Sprintf("/actions/jobs/%d/logs", id), &log)
		return log, old(err)
	}
	path := fmt.Sprintf("/actions/runs/%d/jobs/%d/rerun", run, id)
	if strings.Contains(version, "+gitea-") { // Forgejo
		path = fmt.Sprintf("/actions/jobs/%d/rerun", id)
	}
	return "", old(c.call(ctx, "POST", path, nil, nil))
}

// bitbucketJob reads the failed steps of a pipeline. Bitbucket's API has no
// rerun: a new pipeline on the same target does the same.
func (c *client) bitbucketJob(ctx context.Context, head string, ck Check, rerun bool) (string, error) {
	var list struct {
		Values []struct {
			UUID   string
			Build  int `json:"build_number"`
			Target fields
		}
	}
	if err := c.get(ctx, "/pipelines?pagelen=100&sort=-created_on&target.commit.hash="+url.QueryEscape(head), &list); err != nil {
		return "", err
	}
	for _, v := range list.Values {
		if fmt.Sprint(v.Build) != ck.Job {
			continue
		}
		if rerun {
			return "", c.call(ctx, "POST", "/pipelines", fields{"target": sameTarget(v.Target)}, nil)
		}
		pipeline := "/pipelines/" + url.PathEscape(v.UUID) + "/steps"
		var steps struct {
			Values []struct {
				UUID, Name string
				State      struct{ Result struct{ Name string } }
			}
		}
		if err := c.get(ctx, pipeline+"?pagelen=100", &steps); err != nil {
			return "", err
		}
		var parts []logPart
		for _, s := range steps.Values {
			if s.State.Result.Name == "FAILED" || s.State.Result.Name == "ERROR" {
				parts = append(parts, logPart{s.Name, pipeline + "/" + url.PathEscape(s.UUID) + "/log"})
			}
		}
		return c.logs(ctx, parts)
	}
	return "", errors.New("在这个提交的流水线里找不到这项检查，请刷新后重试")
}

// sameTarget is a pipeline's target as a new pipeline takes it: what the
// server adds for reading is left out.
func sameTarget(old fields) fields {
	out := fields{}
	for _, k := range []string{"type", "ref_type", "ref_name", "source", "destination"} {
		if old[k] != nil {
			out[k] = old[k]
		}
	}
	for _, k := range []string{"commit", "destination_commit"} {
		if o, ok := old[k].(fields); ok {
			out[k] = fields{"type": "commit", "hash": o["hash"]}
		}
	}
	if o, ok := old["pullrequest"].(fields); ok {
		out["pullrequest"] = fields{"id": o["id"]}
	}
	// The default pipeline has no pattern to name it by.
	if o, ok := old["selector"].(fields); ok && o["pattern"] != nil {
		out["selector"] = fields{"type": o["type"], "pattern": o["pattern"]}
	}
	return out
}

func (c *client) azureJob(ctx context.Context, ck Check, rerun bool) (string, error) {
	if rerun && ck.Run != "" {
		// The branch policy queues its own build, so that the request counts
		// the new result.
		return "", c.call(ctx, "PATCH", c.project+"/_apis/policy/evaluations/"+ck.Run, nil, nil)
	}
	build := c.project + "/_apis/build/builds/" + ck.Job
	if rerun {
		return "", c.call(ctx, "PATCH", build+"?retry=true", fields{}, nil)
	}
	var timeline struct {
		Records []struct {
			Type, Name, Result string
			Log                *struct{ ID int }
		}
	}
	if err := c.get(ctx, build+"/timeline", &timeline); err != nil {
		return "", err
	}
	var parts []logPart
	for _, r := range timeline.Records {
		if r.Type == "Task" && r.Result == "failed" && r.Log != nil {
			parts = append(parts, logPart{r.Name, fmt.Sprintf("%s/logs/%d", build, r.Log.ID)})
		}
	}
	return c.logs(ctx, parts)
}

type logPart struct{ name, path string }

// logs reads the logs of a check's failed steps, the end of each: together
// they fit what the page shows.
func (c *client) logs(ctx context.Context, parts []logPart) (string, error) {
	parts = parts[:min(len(parts), 8)]
	var b strings.Builder
	for _, p := range parts {
		var log string
		if err := c.get(ctx, p.path, &log); err != nil {
			return "", err
		}
		if keep := (logTail - 2000) / len(parts); len(log) > keep {
			log = "…\n" + strings.ToValidUTF8(log[len(log)-keep:], "")
		}
		fmt.Fprintf(&b, "── %s ──\n%s\n", p.name, strings.TrimSpace(log))
	}
	return b.String(), nil
}
