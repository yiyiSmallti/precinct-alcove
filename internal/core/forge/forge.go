// Package forge reads the pull request of a session's branch from the
// forge its repository's origin is on, for the session's side panel: its
// state, whether it merges, its checks (CI) and its comments.
//
// Organisation code is on Gitea (members push with their own git
// credentials, Cloister holds none), so Gitea goes first: any origin host
// whose /api/v1/version answers is Gitea (or Forgejo), read with the git
// credential the member pushes with. github.com goes through the GitHub
// CLI the user's agent opens pull requests with. Hosted providers use repository-scoped tokens.
package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PR is a pull request as the side panel shows it.
type PR struct {
	Forge  string
	URL    string
	Number int
	Title  string
	// State is open, merged or closed (closed without merging).
	State string
	Draft bool
	// Mergeable is mergeable, conflicting or "" when the forge does not
	// know (yet).
	Mergeable string
	// Review is approved, changes_requested or "" (none decided yet).
	Review    string
	Branch    string // the head branch
	Base      string
	Head      string // the head commit
	MergedAt  time.Time
	ClosedAt  time.Time
	Checks    []Check
	Comments  []Comment
	Body      string
	Reviewers []string
	Auto      bool
	// AutoWait is what an automatic merge by Alcove itself waits for.
	AutoWait string
	NodeID   string
	// People are the Reviewers with the ids their forge removes them by; an
	// id it did not give is "".
	People []Person
	// Warning says why the verdict or the checks could not be read in full;
	// Note what else the page leaves out (a long list, a discussion).
	Warning string
	Note    string
	// Labels are the ones on the request.
	Labels []Label
}

// Check is one status or check run of the head commit: State is pending,
// success, failure or skipped.
type Check struct {
	Job      string
	Workflow bool // Job identifies the workflow run when GitHub has no job link.
	// Run is the rest of the job's address where a number alone does not
	// name it: the GitLab project or the Gitea run it is in, or the Azure
	// policy evaluation that queues it.
	Run   string
	Name  string
	State string
	URL   string
}

// Comment is a comment on the pull request, a review's summary, or a
// review comment on a line (Path set, "file:line").
type Comment struct {
	ID                   string
	Thread               string
	Root                 string
	Resolvable, Resolved bool
	Author               string
	Body                 string
	Path                 string
	// Review is a review's verdict (approved, changes_requested) on a
	// review summary; "" on a plain comment.
	Review string
	At     time.Time
}

// Passed counts the checks that passed (success or skipped).
func (p *PR) Passed() int {
	n := 0
	for _, c := range p.Checks {
		if c.State == "success" || c.State == "skipped" {
			n++
		}
	}
	return n
}

// ChecksState sums the checks up: failure if one failed, pending while one
// runs, success once all passed, "" with none.
func (p *PR) ChecksState() string {
	if len(p.Checks) == 0 {
		return ""
	}
	pending := false
	for _, c := range p.Checks {
		switch c.State {
		case "failure":
			return "failure"
		case "pending":
			pending = true
		}
	}
	if pending {
		return "pending"
	}
	return "success"
}

// Options are what Lookup needs from Alcove.
type Options struct {
	Credentials func(web string) (Access, error)
	// GitHubCLI finds gh and the variables to run it with; "" when it is
	// not installed. Called only for a github.com origin.
	GitHubCLI func(ctx context.Context) (string, []string)
}

// Lookup finds the pull request of dir's branch, or reads the one at known
// (a URL Lookup returned before) when it is set: the session keeps its
// pull request once the branch is merged and deleted. nil, nil when the
// branch has none, dir is no repository with an origin, or dir is on no
// branch.
func Lookup(ctx context.Context, dir, known string, o Options) (*PR, error) {
	origin, err := git(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return nil, nil // no repository, or one without an origin
	}
	r, err := parseRemote(origin)
	if err != nil {
		return nil, nil
	}
	branch := ""
	if known == "" {
		b, err := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			return nil, nil // detached
		}
		branch = b
	}
	c, err := connect(ctx, dir, r, o)
	if err != nil || c == nil {
		return nil, err
	}
	if known == "" {
		return c.byBranch(ctx, branch, o)
	}
	if c, err = c.at(ctx, known, o); err != nil {
		return nil, err
	}
	return c.read(ctx, "", known, nil)
}

// remote is an origin URL taken apart: the web base the repository's path
// hangs off (a Gitea may live under a sub-path), owner and name.
type remote struct {
	scheme, host string // host with its port
	base         string // scheme://host[/sub-path]
	owner, name  string
	// path is the remote's path as it is, a deployment's sub-path and
	// .git included: what git's credential helpers saw on a push.
	path string
	// user is the account an https origin names (https://user@host/...):
	// the credential helpers pick that account's credential.
	user string
	ssh  bool
}

var scpRemote = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

func parseRemote(raw string) (remote, error) {
	raw = strings.TrimSpace(raw)
	var r remote
	var path string
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		r.scheme, r.host, path = u.Scheme, u.Host, u.Path
		if u.User != nil {
			r.user = u.User.Username()
		}
		if u.Scheme == "ssh" || u.Scheme == "git" {
			// ssh://git@host:2222/owner/name: the web side is https on
			// the bare host.
			r.ssh, r.scheme, r.host, r.user = true, "https", u.Hostname(), ""
		}
	} else if m := scpRemote.FindStringSubmatch(raw); m != nil && !strings.Contains(m[1], `\`) {
		r.ssh, r.scheme, r.host, path = true, "https", m[1], "/"+m[2]
	} else {
		return remote{}, fmt.Errorf("origin %q is no URL", raw)
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git"), "/"), "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[len(parts)-2] == "" {
		return remote{}, fmt.Errorf("origin %q names no owner/repository", raw)
	}
	r.owner, r.name = parts[len(parts)-2], parts[len(parts)-1]
	r.path = strings.TrimPrefix(path, "/")
	r.base = r.scheme + "://" + r.host
	if sub := parts[:len(parts)-2]; len(sub) > 0 && !r.ssh {
		r.base += "/" + strings.Join(sub, "/")
	}
	return r, nil
}

var pullNumber = regexp.MustCompile(`(?i)/(?:pulls?|pull-requests|merge_requests|pullrequest)/(\d+)`)

// NumberOf is the pull request number in a pull request's URL, 0 when it
// names none.
func NumberOf(u string) int {
	if m := pullNumber.FindStringSubmatch(u); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
