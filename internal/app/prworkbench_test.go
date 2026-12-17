package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func TestPRWorkbenchWatch(t *testing.T) {
	a := &App{cfg: Config{DataDir: t.TempDir()}}
	p := &forge.PR{URL: "https://github.com/team/app/pull/8", Number: 8, State: "open", Mergeable: "conflicting", Checks: []forge.Check{{Name: "build", State: "pending"}}}
	enabled := true
	save := func(toggle *bool) PRWatch {
		t.Helper()
		w, e := a.UpdatePRWatch("ws", "task", p, 2, toggle)
		if e != nil {
			t.Fatal(e)
		}
		return w
	}
	if len(save(&enabled).Notices) != 0 {
		t.Fatal("initial snapshot generated notice")
	}
	p.Checks[0].State = "failure"
	p.Review = "changes_requested"
	p.Mergeable = "mergeable"
	save(nil)
	p.Warning = "unavailable"
	p.Review = ""
	w := save(nil)
	if len(w.Notices) != 1 || w.Notices[0].Turn != 2 || !strings.Contains(w.Notices[0].Text, "冲突已解决") || !strings.Contains(w.Notices[0].Text, "build") || !strings.Contains(w.Notices[0].Text, "要求修改") {
		t.Fatal(w)
	}
	enabled = false
	save(&enabled)
	p.Warning = ""
	if len(save(nil).Notices) != 1 {
		t.Fatal("disabled watcher recorded change")
	}
	if other, _ := a.UpdatePRWatch("ws", "other", p, 0, nil); other.Enabled || len(other.Notices) != 0 {
		t.Fatal("cross-task notice")
	}
}

func TestPRWorkbenchSecret(t *testing.T) {
	dir := t.TempDir()
	data := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "git@code.example:org/proj.git"}} {
		if e := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); e != nil {
			t.Fatal(e)
		}
	}
	a := &App{cfg: Config{DataDir: data, Secrets: &credentials.MemorySecrets{}}}
	const sample = "fixture"
	access := forge.Access{Token: sample, Provider: "gitlab"}
	web := "https://code.example/org/proj"
	if e := a.SavePRAccess(t.Context(), dir, web, access); e != nil {
		t.Fatal(e)
	}
	if got, e := a.forgeCredentials(web); e != nil || got != access {
		t.Fatal("credential not saved")
	}
	if got, _ := a.forgeCredentials(web + "2"); got.Token != "" {
		t.Fatal("shared credential across repositories")
	}
	if files, e := os.ReadDir(data); e != nil || len(files) != 0 {
		t.Fatal(files, e)
	}
	if r, e := a.PRRepository(t.Context(), dir); e != nil || r.Provider != "gitlab" {
		t.Fatal(r, e)
	}
}
