package shell

import (
	"errors"
	"fmt"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestOrchDepWords(t *testing.T) {
	for _, st := range []string{"pending", "ready", "dispatched", "blocked", "completed", "failed", "cancelled"} {
		if _, word := orchStatusMark(st); word == st {
			t.Errorf("%s has no word", st)
		}
	}
	if got := orchDepError(fmt.Errorf("wrapped: %w", app.ErrDepCycle)); got != tx("会形成循环依赖，没有添加") {
		t.Fatal(got)
	}
	if got := orchDepError(app.ErrDepLocked); got == describe(errors.New("x")) {
		t.Fatal(got)
	}
	deps := app.OrchDeps{
		Graph: [][]app.OrchDep{{{ID: "a", Title: "甲"}, {ID: "b", Title: "乙"}}, {{ID: "c", Title: "丙"}}},
		Edges: [][2]string{{"a", "c"}, {"b", "c"}},
	}
	if got := orchWaitsFor(deps, "c"); got != "甲"+tx("、")+"乙" {
		t.Fatal(got)
	}
	if got := orchWaitsFor(deps, "a"); got != "" {
		t.Fatal(got)
	}
}
