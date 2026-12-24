package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func mobileTestApp(t *testing.T) (*App, string, string) {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := a.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	return a, w.ID, dir
}

func TestMobileRolesAndFiles(t *testing.T) {
	a, id, dir := mobileTestApp(t)
	call := func(role, method string, r mobileRequest) (any, error) {
		r.WorkspaceID = id
		raw, _ := json.Marshal(r)
		return a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: role}, method, raw)
	}
	for _, m := range []string{mesh.MethodFilesWrite, mesh.MethodGitStage, mesh.MethodGitPush, mesh.MethodGitCommit, mesh.MethodPRMerge, mesh.MethodBotSave, mesh.MethodBotList, mesh.MethodBotSkills, mesh.MethodAutomationPause} {
		if mesh.IsReadOnlyMethod(m) {
			t.Fatal(m)
		}
		if _, err := call(mesh.RoleReadOnly, m, mobileRequest{}); !errors.Is(err, errMobileRole) {
			t.Fatal(m, err)
		}
	}
	name := "a b.txt"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("one\nTWO\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(dir, name), filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"../a", "/tmp", "C:/tmp", "..\\a", ".git/config", "link"} {
		if _, err := call(mesh.RoleReadOnly, mesh.MethodFilesRead, mobileRequest{Path: p}); err == nil {
			t.Fatal(p)
		}
	}
	result, err := call(mesh.RoleReadOnly, mesh.MethodFilesSearch, mobileRequest{Query: "two"})
	if err != nil {
		t.Fatal(err)
	}
	rows := result.(mobileResult)["entries"].([]mobileResult)
	if len(rows) != 1 || rows[0]["line"] != 2 {
		t.Fatal(rows)
	}
	read, err := call(mesh.RoleReadOnly, mesh.MethodFilesRead, mobileRequest{Path: name})
	if err != nil {
		t.Fatal(err)
	}
	text := "changed"
	change := mobileRequest{Revision: read.(mobileResult)["revision"].(string), Path: name, Text: &text}
	if _, err = call(mesh.RoleFull, mesh.MethodFilesWrite, change); err != nil {
		t.Fatal(err)
	}
	if _, err = call(mesh.RoleFull, mesh.MethodFilesWrite, change); err == nil {
		t.Fatal("stale revision accepted")
	}
	b, _ := os.ReadFile(filepath.Join(dir, name))
	if string(b) != text {
		t.Fatal(string(b))
	}
}

func TestMobileGitAndMerge(t *testing.T) {
	ctx := context.Background()
	dir, origin := t.TempDir(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "user@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "user@example.invalid")
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v", b, e)
		}
		return string(b)
	}
	run("init", "-b", "topic")
	run("init", "--bare", origin)
	run("remote", "add", "origin", origin)
	for _, name := range []string{"a b", "other"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, e := mobileGit(ctx, dir, mesh.MethodGitStage, mobileRequest{Paths: []string{"a b"}}); e != nil {
		t.Fatal(e)
	}
	review := func() mobileRequest {
		t.Helper()
		result, err := mobileGit(ctx, dir, mesh.MethodGitStatus, mobileRequest{})
		if err != nil {
			t.Fatal(err)
		}
		status := result.(mobileResult)
		return mobileRequest{Message: "initial", Branch: status["branch"].(string), Revision: status["revision"].(string)}
	}
	stale := review()
	run("add", "other")
	if _, e := mobileGit(ctx, dir, mesh.MethodGitCommit, stale); e == nil {
		t.Fatal("unseen staged file committed")
	}
	run("rm", "--cached", "other")
	run("branch", "-m", "different")
	if _, e := mobileGit(ctx, dir, mesh.MethodGitCommit, stale); e == nil {
		t.Fatal("wrong branch committed")
	}
	run("branch", "-m", "topic")
	if err := os.WriteFile(filepath.Join(dir, "a b"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "a b")
	if _, e := mobileGit(ctx, dir, mesh.MethodGitCommit, stale); e == nil {
		t.Fatal("changed blob committed")
	}
	if _, e := mobileGit(ctx, dir, mesh.MethodGitCommit, review()); e != nil {
		t.Fatal(e)
	}
	result, e := mobileGit(ctx, dir, mesh.MethodGitStatus, mobileRequest{})
	if e != nil {
		t.Fatal(e)
	}
	rows := result.(mobileResult)["files"].([]mobileResult)
	if len(rows) != 1 || rows[0]["path"] != "other" {
		t.Fatal(rows)
	}
	if _, e := mobileGit(ctx, dir, mesh.MethodGitPush, mobileRequest{Head: "topic", Confirmed: true}); e != nil {
		t.Fatal(e)
	}
	if run("--git-dir", origin, "rev-parse", "topic") != run("rev-parse", "HEAD") {
		t.Fatal("push")
	}
	if runtime.GOOS == "windows" {
		return
	}
	gh := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nif [ \"$2\" = view ]; then echo '{\"headRefOid\":\""+strings.Repeat("a", 40)+"\",\"baseRefName\":\"main\"}'; exit; fi\necho \"$*\" > args\n"), 0700); err != nil {
		t.Fatal(err)
	}
	req := mobileRequest{Head: strings.Repeat("a", 40), Number: 7, Base: "main", Strategy: "squash"}
	if _, e = mobilePR(ctx, dir, gh, nil, mesh.MethodPRMerge, req); e == nil {
		t.Fatal("no confirmation")
	}
	req.Confirmed = true
	for _, base := range []string{"", "other"} {
		req.Base = base
		if _, e = mobilePR(ctx, dir, gh, nil, mesh.MethodPRMerge, req); e == nil {
			t.Fatal("unconfirmed base")
		}
		if _, e = os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(e) {
			t.Fatal("merge ran")
		}
	}
	req.Base = "main"
	if _, e = mobilePR(ctx, dir, gh, nil, mesh.MethodPRMerge, req); e != nil {
		t.Fatal(e)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if strings.TrimSpace(string(args)) != "pr merge 7 --squash --match-head-commit "+req.Head {
		t.Fatal(string(args))
	}
}

func TestMobileBotScheduleAndAttachment(t *testing.T) {
	a, _, _ := mobileTestApp(t)
	r := mobileRequest{Name: "小助手", Soul: "整理周报"}
	bot, err := a.mobileSaveBot(r)
	if err != nil {
		t.Fatal(err)
	}
	r.ID = bot.(mobileResult)["id"].(string)
	r.Revision = bot.(mobileResult)["revision"].(string)
	r.Name = "新名字"
	if _, err = a.mobileSaveBot(r); err != nil {
		t.Fatal(err)
	}
	if _, err = a.mobileSaveBot(r); err == nil {
		t.Fatal("stale bot change")
	}
	auto, err := a.SaveAutomation(AutomationInput{Bot: r.ID, Name: "test", Prompt: "test", Cron: "0 9 * * *", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if err = a.mobilePause(mobileRequest{Bot: r.ID, ID: auto.ID, Paused: &off}); err != nil {
		t.Fatal(err)
	}
	trs, err := a.ScheduleTriggers(r.ID)
	if err != nil || len(trs) != 1 || trs[0].Paused {
		t.Fatal(trs, err)
	}
	if _, err = a.mobileAttachments("", []mesh.MobileAttachment{{Name: "../x"}}); err == nil {
		t.Fatal("traversal")
	}
	body, err := a.mobileAttachments("", []mesh.MobileAttachment{{Name: "a.txt", Data: []byte("ok")}})
	if err != nil {
		t.Fatal(err)
	}
	_, p, _ := strings.Cut(body, "\n- ")
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "ok" {
		t.Fatal(p, err)
	}
}

func TestMobileBotSkills(t *testing.T) {
	a := newSkillsApp(t)
	defer a.Close()
	r := mobileRequest{Name: "周报助手", Soul: "整理本周项目"}
	created, err := a.mobileSaveBot(r)
	if err != nil {
		t.Fatal(err)
	}
	r.ID = created.(mobileResult)["id"].(string)
	r.Revision = created.(mobileResult)["revision"].(string)
	dir, err := a.CreateSkill(SkillPersonal, "", "report", "整理周报")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	res, err := a.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{Role: mesh.RoleFull}, mesh.MethodBotSkills, raw)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(res)
	if !strings.Contains(string(body), "整理周报") || strings.Contains(string(body), dir) || strings.Contains(string(body), r.Soul) {
		t.Fatal(string(body))
	}
	if _, err := a.mobileBotSkillPage("code"); err == nil {
		t.Fatal("exposed first-party bot settings")
	}
	if err := a.SetSkillEnabled(SkillPersonal, "", dir, "report", false); err != nil {
		t.Fatal(err)
	}
	r.SkillChanges = map[string]bool{"report": true}
	if _, err := a.mobileSaveBot(r); err == nil {
		t.Fatal("enabled a globally disabled skill")
	}
	if err := a.SetSkillEnabled(SkillPersonal, "", filepath.Join(filepath.Dir(dir), disabledDir, "report"), "report", true); err != nil {
		t.Fatal(err)
	}
	r.SkillChanges = map[string]bool{"../report": true}
	if _, err = a.mobileSaveBot(r); err == nil {
		t.Fatal("accepted unknown skill")
	}
	r.SkillChanges = map[string]bool{"report": true}
	updated, err := a.mobileSaveBot(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.mobileSaveBot(r); err == nil {
		t.Fatal("stale update")
	}
	r.Revision = updated.(mobileResult)["revision"].(string)
	r.SkillChanges = nil
	updated, err = a.mobileSaveBot(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := a.Bots.Get(r.ID)
	if err != nil || !strings.Contains(a.botContext(b), "整理周报") {
		t.Fatal(err, b.Skills)
	}
	r.Revision = updated.(mobileResult)["revision"].(string)
	r.SkillChanges = map[string]bool{"report": false}
	if _, err = a.mobileSaveBot(r); err != nil {
		t.Fatal(err)
	}
	b, err = a.Bots.Get(r.ID)
	if err != nil || len(b.Skills) != 0 {
		t.Fatal(err, b.Skills)
	}
}
