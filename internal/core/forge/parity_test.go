package forge

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A branch of a fork goes to the repository the fork was made from, as each
// forge asks for it, and to nowhere else.
func TestCreateFromFork(t *testing.T) {
	for _, tc := range []struct {
		kind, origin, upstream, url string
		reply                       map[string]string
		sent                        []string
	}{
		{"gitlab", "git@gitlab.com:me/repo.git", "https://gitlab.com/team/repo", "https://gitlab.com/team/repo/-/merge_requests/7", map[string]string{
			"GET gitlab.com/api/v4/projects/me%2Frepo":                       `{"id":1,"default_branch":"dev","path_with_namespace":"me/repo","forked_from_project":{"path_with_namespace":"team/repo"}}`,
			"GET gitlab.com/api/v4/projects/team%2Frepo":                     `{"id":2,"default_branch":"trunk","path_with_namespace":"team/repo"}`,
			"GET gitlab.com/api/v4/projects/team%2Frepo/repository/branches": `[{"name":"trunk"},{"name":"release/1"}]`,
			"POST gitlab.com/api/v4/projects/me%2Frepo/merge_requests":       `{"iid":7}`,
		}, []string{"projects/me%2Frepo/merge_requests", `"target_project_id":2`, `"allow_collaboration":true`, `"source_branch":"feat/item"`}},
		{"bitbucket", "git@bitbucket.org:me/repo.git", "https://bitbucket.org/team/repo", "https://bitbucket.org/team/repo/pull-requests/7", map[string]string{
			"GET api.bitbucket.org/2.0/repositories/me/repo":                 `{"full_name":"me/repo","mainbranch":{"name":"dev"},"parent":{"full_name":"team/repo"}}`,
			"GET api.bitbucket.org/2.0/repositories/team/repo":               `{"full_name":"team/repo","mainbranch":{"name":"trunk"}}`,
			"GET api.bitbucket.org/2.0/repositories/team/repo/refs/branches": `{"values":[{"name":"trunk"},{"name":"release/1"}]}`,
			"POST api.bitbucket.org/2.0/repositories/team/repo/pullrequests": `{"id":7}`,
		}, []string{"repositories/team/repo/pullrequests", `"repository":{"full_name":"me/repo"}`}},
		{"azure", "git@ssh.dev.azure.com:v3/org/mine/repo", "https://dev.azure.com/org/Main%20Project/_git/repo", "https://dev.azure.com/org/Main%20Project/_git/repo/pullrequest/7", map[string]string{
			"GET dev.azure.com/org/mine/_apis/git/repositories/repo":                         `{"id":"fork-1","defaultBranch":"refs/heads/dev","parentRepository":{"name":"repo","project":{"name":"Main Project"}}}`,
			"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo":               `{"id":"up-1","defaultBranch":"refs/heads/trunk"}`,
			"GET dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/refs":          `{"value":[{"name":"refs/heads/trunk"},{"name":"refs/heads/release/1"}]}`,
			"POST dev.azure.com/org/Main%20Project/_apis/git/repositories/repo/pullrequests": `{"pullRequestId":7}`,
		}, []string{"Main%20Project", `"repository":{"id":"fork-1"}`}},
		{Gitea, "git@code.example:me/app.git", "https://code.example/team/app", "https://code.example/team/app/pulls/7", map[string]string{
			"GET code.example/api/v1/version":                  `{"version":"1.22.3"}`,
			"GET code.example/api/v1/repos/me/app":             `{"full_name":"me/app","default_branch":"dev","parent":{"full_name":"team/app"}}`,
			"GET code.example/api/v1/repos/team/app":           `{"full_name":"team/app","default_branch":"trunk"}`,
			"GET code.example/api/v1/repos/team/app/reviewers": `[{"login":"lee"}]`,
			"POST code.example/api/v1/repos/team/app/pulls":    `{"number":7}`,
		}, []string{"repos/team/app/pulls", `"head":"me:feat/item"`}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a := &answers{t: t, reply: tc.reply}
			standIn(t, a.ServeHTTP)
			dir, o := checkout(t, tc.origin), with(tc.kind)
			repo, err := Identify(t.Context(), dir, o)
			if err != nil {
				t.Fatal(err)
			}
			do := func(q Request) (Result, error) { q.Repo = repo; return Execute(t.Context(), dir, o, q) }
			res, err := do(Request{Action: "targets"})
			if err != nil || len(res.Targets) != 2 || res.Targets[0].Base != "dev" || res.Targets[1].Base != "trunk" || res.Targets[1].Web != tc.upstream || res.Note != "" {
				t.Fatal(res, err, a.asked)
			}
			if tc.kind == Gitea {
				if res, err = do(Request{Action: "people", Title: "lee", Target: tc.upstream}); err != nil || len(res.People) != 1 {
					t.Fatal(res, err)
				}
			} else if res, err = do(Request{Action: "branches", Target: tc.upstream}); err != nil || strings.Join(res.Branches, " ") != "trunk release/1" {
				t.Fatal(res, err, a.asked)
			}
			// The same branch name on both sides is two branches here.
			res, err = do(Request{Action: "create", Title: "new", Base: "feat/item", Target: tc.upstream, Maintainers: true})
			if err != nil || res.Created != 7 || res.URL != tc.url {
				t.Fatal(res, err, a.asked)
			}
			last := a.asked[len(a.asked)-1]
			for _, want := range tc.sent {
				if !strings.Contains(last, want) {
					t.Errorf("no %s in %s", want, last)
				}
			}
			before := len(a.asked)
			for _, web := range []string{"https://elsewhere.example/team/repo", tc.upstream + "-other"} {
				if _, err = do(Request{Action: "create", Title: "new", Base: "trunk", Target: web}); err == nil {
					t.Error("sent to", web)
				}
			}
			for _, q := range a.asked[before:] {
				if strings.HasPrefix(q, "POST") {
					t.Error("wrote", q)
				}
			}
		})
	}
}

func TestCreateFromForkGitHub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	upstreams.Clear()
	dir := checkout(t, "git@github.com:me/repo.git")
	bin := filepath.Join(dir, "gh")
	script := `#!/bin/sh
case "$*" in
 *"POST repos/acme/repo/pulls "*) cat > "$0.sent"; echo '{"number":7}' ;;
 *"POST repos/me/repo/pulls "*) exit 4 ;;
 *"GET repos/me/repo") echo '{"default_branch":"main","full_name":"me/repo","parent":{"full_name":"mid/repo"}}' ;;
 *"GET repos/mid/repo") echo '{"default_branch":"main","full_name":"mid/repo","parent":{"full_name":"acme/repo"}}' ;;
 *"GET repos/acme/repo") echo '{"default_branch":"trunk","full_name":"acme/repo"}' ;;
 *graphql*) cat >> "$0.graph"; echo '{"data":{}}' ;;
 *) echo "unexpected $*" >&2; exit 3 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	o := Options{GitHubCLI: ghAt(bin)}
	repo, _ := Identify(t.Context(), dir, o)
	res, err := Execute(t.Context(), dir, o, Request{Repo: repo, Action: "targets"})
	if err != nil || len(res.Targets) != 3 || res.Targets[2] != (Target{"https://github.com/acme/repo", "acme/repo", "trunk"}) {
		t.Fatal(res, err)
	}
	res, err = Execute(t.Context(), dir, o, Request{Repo: repo, Action: "create", Title: "x", Base: "trunk", Draft: true, Target: res.Targets[2].Web})
	sent, _ := os.ReadFile(bin + ".sent")
	if err != nil || res.URL != "https://github.com/acme/repo/pull/7" || !strings.Contains(string(sent), `"head":"me:feat/item"`) || !strings.Contains(string(sent), `"maintainer_can_modify":false`) || strings.Contains(string(sent), "head_repo") {
		t.Fatal(res, err, string(sent))
	}
	p := &PR{Forge: "github", Number: 7, URL: repo.Link(7), State: "open", NodeID: "PR1"}
	for _, action := range []string{"ready", "draft"} {
		if _, err := Execute(t.Context(), dir, o, Request{Repo: repo, PR: p, Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	graph, _ := os.ReadFile(bin + ".graph")
	if !strings.Contains(string(graph), "markPullRequestReadyForReview") || !strings.Contains(string(graph), "convertPullRequestToDraft") {
		t.Fatal(string(graph))
	}
}

func TestReadyTitle(t *testing.T) {
	for _, tc := range [][3]string{
		{"gitlab", "Draft: fix", "fix"}, {"gitlab", "[Draft] WIP: fix", "fix"}, {"gitlab", "(draft) fix", "fix"}, {"gitlab", "Drafting board", "Drafting board"}, {"gitlab", "draft:", ""},
		{Gitea, "WIP: fix", "fix"}, {Gitea, "[wip]fix", "fix"}, {Gitea, "Draft: fix", "Draft: fix"},
	} {
		if got := readyTitle(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%v: %q", tc, got)
		}
	}
}

type hostedCase struct{ kind, origin, pull, write string }

var hostedCases = []hostedCase{
	{"gitlab", "git@gitlab.com:team/repo.git", "gitlab.com/api/v4/projects/team%2Frepo/merge_requests/7", "PUT "},
	{"bitbucket", "git@bitbucket.org:team/repo.git", "api.bitbucket.org/2.0/repositories/team/repo/pullrequests/7", "PUT "},
	{Gitea, "git@code.example:team/repo.git", "code.example/api/v1/repos/team/repo/pulls/7", "PATCH "},
	{"azure", "git@ssh.dev.azure.com:v3/org/proj/repo", "dev.azure.com/org/proj/_apis/git/repositories/repo/pullrequests/7", "PATCH "},
}

func (tc hostedCase) detail(title, body string, draft bool) string {
	flag := map[bool]string{true: "true", false: "false"}[draft]
	switch tc.kind {
	case "gitlab":
		return `{"iid":7,"title":"` + title + `","description":"` + body + `","draft":` + flag + `,"state":"opened","source_branch":"b","target_branch":"main","sha":"abc","labels":["bug"],"diff_refs":{"base_sha":"b1","start_sha":"s1","head_sha":"abc"}}`
	case "bitbucket":
		return `{"id":7,"title":"` + title + `","description":"` + body + `","draft":` + flag + `,"state":"OPEN","reviewers":[{"uuid":"{11111111-2222-3333-4444-555555555555}","display_name":"Lee"}],"source":{"branch":{"name":"b"},"commit":{"hash":"abc"}},"destination":{"branch":{"name":"main"}}}`
	case "azure":
		return `{"pullRequestId":7,"title":"` + title + `","description":"` + body + `","isDraft":` + flag + `,"status":"active","sourceRefName":"refs/heads/b","targetRefName":"refs/heads/main","lastMergeSourceCommit":{"commitId":"abc"},"labels":[{"id":"x","name":"bug"}]}`
	}
	return `{"number":7,"title":"` + title + `","body":"` + body + `","draft":` + flag + `,"state":"open","head":{"ref":"b","sha":"abc"},"base":{"ref":"main"},"labels":[{"id":4,"name":"bug"}]}`
}

func (tc hostedCase) open(t *testing.T) (*answers, func(Request) error, *PR) {
	a := &answers{t: t, reply: map[string]string{"GET code.example/api/v1/version": `{"version":"1.22.3"}`}}
	standIn(t, a.ServeHTTP)
	dir, o := checkout(t, tc.origin), with(tc.kind)
	repo, err := Identify(t.Context(), dir, o)
	if err != nil {
		t.Fatal(err)
	}
	p := &PR{Forge: tc.kind, Number: 7, URL: repo.Link(7), State: "open", Title: "old", Body: "text", Branch: "b", Base: "main", Head: "abc"}
	return a, func(q Request) error {
		q.Repo, q.PR = repo, p
		_, err := Execute(t.Context(), dir, o, q)
		return err
	}, p
}

// A draft becomes ready and a draft again on every forge; an answer that
// still says draft is no success.
func TestDraftState(t *testing.T) {
	mark := map[string]string{"gitlab": "Draft: ", Gitea: "WIP: "}
	for _, tc := range hostedCases {
		t.Run(tc.kind, func(t *testing.T) {
			a, do, _ := tc.open(t)
			a.reply["GET "+tc.pull] = tc.detail(mark[tc.kind]+"old", "text", true)
			a.reply[tc.write+tc.pull] = tc.detail("old", "text", false)
			if err := do(Request{Action: "ready"}); err != nil {
				t.Fatal(err, a.asked)
			}
			want := map[string]string{"gitlab": `{"title":"old"}`, Gitea: `{"title":"old"}`, "azure": `{"isDraft":false}`, "bitbucket": `"draft":false`}[tc.kind]
			if last := a.asked[len(a.asked)-1]; !strings.Contains(last, want) || tc.kind == "bitbucket" && (!strings.Contains(last, "11111111-2222") || !strings.Contains(last, `"description":"text"`)) {
				t.Fatal(last)
			}
			if tc.kind != "azure" {
				a.reply[tc.write+tc.pull] = tc.detail("old", "text", true)
				if err := do(Request{Action: "ready"}); err == nil {
					t.Fatal("still a draft, and passed")
				}
			}
			a.reply["GET "+tc.pull] = tc.detail("old", "text", false)
			a.reply[tc.write+tc.pull] = tc.detail(mark[tc.kind]+"old", "text", true)
			if err := do(Request{Action: "draft"}); err != nil {
				t.Fatal(err)
			}
			want = map[string]string{"gitlab": `{"title":"Draft: old"}`, Gitea: `{"title":"WIP: old"}`, "azure": `{"isDraft":true}`, "bitbucket": `"draft":true`}[tc.kind]
			if last := a.asked[len(a.asked)-1]; !strings.Contains(last, want) {
				t.Fatal(last)
			}
		})
	}
}

func TestEditRequest(t *testing.T) {
	for _, tc := range hostedCases {
		t.Run(tc.kind, func(t *testing.T) {
			a, do, _ := tc.open(t)
			a.reply["GET "+tc.pull] = tc.detail("old", "text", false)
			a.reply[tc.write+tc.pull] = tc.detail("new", "words", false)
			writes := func() (out []string) {
				for _, q := range a.asked {
					if strings.HasPrefix(q, tc.write) {
						out = append(out, q)
					}
				}
				return
			}
			if err := do(Request{Action: "edit", Title: "old", Body: "text", Base: "main"}); err == nil || len(writes()) != 0 {
				t.Fatal("wrote nothing new", err)
			}
			if err := do(Request{Action: "edit", Title: "new", Body: "text", Base: "dev"}); err != nil {
				t.Fatal(err)
			}
			all := strings.Join(writes(), "\n")
			for _, want := range []string{`"title":"new"`, `dev"`} {
				if !strings.Contains(all, want) {
					t.Errorf("no %s in %s", want, all)
				}
			}
			if tc.kind == "azure" && (len(writes()) != 2 || strings.Contains(writes()[0], "title")) {
				t.Error("the target goes on its own:", all)
			}
			// Someone else's words are not written over.
			a.reply["GET "+tc.pull] = tc.detail("old", "theirs", false)
			before := len(writes())
			if err := do(Request{Action: "edit", Title: "old", Body: "mine", Base: "main"}); err != errChanged || len(writes()) != before {
				t.Fatal(err)
			}
		})
	}
}

func TestLabelsAndLineComments(t *testing.T) {
	for _, tc := range hostedCases {
		t.Run(tc.kind, func(t *testing.T) {
			a, do, p := tc.open(t)
			a.reply["GET "+tc.pull] = tc.detail("old", "text", false)
			a.reply["PUT "+tc.pull] = "{}"
			repo := strings.TrimSuffix(strings.TrimSuffix(tc.pull, "/7"), map[string]string{"gitlab": "/merge_requests", Gitea: "/pulls"}[tc.kind])
			for _, k := range []string{"POST " + repo + "/issues/7/labels", "DELETE " + repo + "/issues/7/labels/4", "POST " + tc.pull + "/labels", "DELETE " + tc.pull + "/labels/bug",
				"POST " + tc.pull + "/comments", "POST " + tc.pull + "/threads", "POST " + tc.pull + "/discussions", "POST " + tc.pull + "/reviews"} {
				a.reply[k] = "{}"
			}
			l := Label{ID: "4", Name: "bug"}
			on, off := do(Request{Action: "label", Label: l}), do(Request{Action: "unlabel", Label: l})
			if tc.kind == "bitbucket" {
				if on == nil || off == nil {
					t.Fatal("Bitbucket has no labels")
				}
			} else if on != nil || off != nil {
				t.Fatal(on, off, a.asked)
			}
			it := Item{Path: "src/a.go", OldPath: "src/old.go"}
			for _, at := range []struct {
				spot Spot
				want map[string]string
			}{
				{Spot{Old: 3, New: 4, Width: 9}, map[string]string{"gitlab": `"new_line":4,"new_path":"src/a.go","old_line":3,"old_path":"src/old.go"`, "bitbucket": `"inline":{"path":"src/a.go","to":4}`, Gitea: `"new_position":4`, "azure": `"rightFileEnd":{"line":4,"offset":10}`}},
				{Spot{Old: 3}, map[string]string{"gitlab": `"old_line":3`, "bitbucket": `"inline":{"from":3,"path":"src/old.go"}`, Gitea: `"old_position":3`, "azure": `"leftFileStart":{"line":3`}},
			} {
				if err := do(Request{Action: "lineComment", Item: it, Spot: at.spot, Body: "看这里"}); err != nil {
					t.Fatal(err)
				}
				if last := a.asked[len(a.asked)-1]; !strings.Contains(last, at.want[tc.kind]) {
					t.Error(last)
				}
			}
			p.Head = "before"
			if err := do(Request{Action: "lineComment", Item: it, Spot: Spot{New: 4}, Body: "x"}); err != errChangedHead {
				t.Fatal("commented on a line of another commit:", err)
			}
		})
	}
}

func TestReadyToMerge(t *testing.T) {
	ok := []Check{{State: "success"}}
	for name, tc := range map[string]struct {
		p        PR
		approval bool
		want     bool
	}{
		"passed":        {PR{Checks: ok}, false, true},
		"no approval":   {PR{Checks: ok}, true, false},
		"approved":      {PR{Checks: ok, Review: "approved"}, true, true},
		"changes asked": {PR{Checks: ok, Review: "changes_requested"}, false, false},
		"pending":       {PR{Checks: []Check{{State: "success"}, {State: "pending"}}}, false, false},
		"failed":        {PR{Checks: []Check{{State: "failure"}, {State: "pending"}}}, false, false},
		"partly read":   {PR{Checks: ok, Warning: "检查：offline"}, false, false},
		"draft":         {PR{Checks: ok, Draft: true}, false, false},
	} {
		if got, why := tc.p.ReadyToMerge(tc.approval); got != tc.want || got == (why != "") {
			t.Error(name, got, why)
		}
	}
}
