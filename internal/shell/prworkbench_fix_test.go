package shell

import (
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

// Handing everything over names what is still open and nothing that is
// settled, and waits for the user's confirmation.
func TestPRWorkbenchFixAll(t *testing.T) {
	pr := &forge.PR{URL: "https://github.com/team/project/pull/5", Number: 5, Branch: "feature", Base: "main",
		Checks: []forge.Check{{Name: "unit", State: "failure"}, {Name: "lint", State: "success"}, {Name: "e2e", State: "failure"}},
		Comments: []forge.Comment{
			{ID: "1", Body: "空指针", Path: "a.go:3", Resolvable: true},
			{ID: "2", Body: "已经改好", Resolvable: true, Resolved: true},
			{ID: "3", Body: "补上测试", Review: "changes_requested"},
			{ID: "4", Body: "随便聊聊"},
		}}
	for _, tc := range []struct {
		action    string
		has, lack []string
	}{
		{"fixChecks", []string{"unit", "e2e"}, []string{"lint", "空指针"}},
		{"fixComments", []string{"空指针", "a.go:3", "补上测试"}, []string{"已经改好", "随便聊聊", "unit"}},
	} {
		d := &prWorkbench{}
		d.ask(tc.action, pr, forge.Comment{}, forge.Check{})
		if d.pending == nil || d.pending.Action != "fix" {
			t.Fatal(tc.action, d.pending)
		}
		for _, s := range tc.has {
			if !strings.Contains(d.pending.Body, s) {
				t.Errorf("%s leaves out %q:\n%s", tc.action, s, d.pending.Body)
			}
		}
		for _, s := range tc.lack {
			if strings.Contains(d.pending.Body, s) {
				t.Errorf("%s names %q:\n%s", tc.action, s, d.pending.Body)
			}
		}
	}
}
