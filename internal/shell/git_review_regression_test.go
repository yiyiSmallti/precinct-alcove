package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func TestGitActionOtherRepo(t *testing.T) {
	s, _ := newShell(t)
	defer s.ClosePreviewServer()
	ws, err := s.App.Workspaces.Create("Git", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = append(s.workspaces, *ws)
	v := s.view(ws.ID)
	tk := s.addTask(v, tasks.Task{ID: "chat-test", Runtime: "index"})
	tk.pr.dir = t.TempDir()
	tk.pr.pr = &forge.PR{Title: "unrelated", Number: 99, Base: "unrelated"}
	g := &gitReview{ws: ws.ID, task: tk.meta.ID}
	for _, id := range []string{"fixChecks", "resolveComments", "pullRequest"} {
		if got := s.gitReviewInput(g, id); *got != (app.GitInput{}) {
			t.Fatalf("foreign PR used: %+v", got)
		}
	}
	tk.pr.dir = ws.Dir
	if s.gitReviewInput(g, "fixChecks").Details == "" || s.gitReviewInput(g, "pullRequest").CurrentTitle != "unrelated" {
		t.Fatal("matching PR lost")
	}
}

func TestGitActionNativeSettings(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 2000)
	if err := s.App.SaveGitRecipe("commitMessage", app.GitRecipe{Runtime: "codex-native"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.gitPrefs != nil && !s.gitPrefs.busy })
	if err := tt.Click("本机模型 ID"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("example-1")
	tt.Frame()
	if err := tt.Click("保存 Git 动作"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.gitPrefs.saved || s.gitPrefs.err != "" })
	r, err := s.App.GitRecipe("commitMessage")
	if err != nil || r.Model != "example-1" || r.Credential != "" || r.Runtime != "codex-native" {
		t.Fatal(r, err)
	}
}
