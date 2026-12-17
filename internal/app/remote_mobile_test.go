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
	for _, m := range []string{mesh.MethodFilesWrite, mesh.MethodGitStage, mesh.MethodGitPush, mesh.MethodGitCommit, mesh.MethodPRMerge, mesh.MethodBotSave, mesh.MethodBotList, mesh.MethodAutomationPause} {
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
	if _, e := mobileGit(ctx, dir, mesh.MethodGitCommit, mobileRequest{Message: "initial"}); e != nil {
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
	if err := os.WriteFile(gh, []byte("#!/bin/sh\necho \"$*\" > args\n"), 0700); err != nil {
		t.Fatal(err)
	}
	req := mobileRequest{Head: strings.Repeat("a", 40), Number: 7, Strategy: "squash"}
	if _, e = mobilePR(ctx, dir, gh, nil, mesh.MethodPRMerge, req); e == nil {
		t.Fatal("no confirmation")
	}
	req.Confirmed = true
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
