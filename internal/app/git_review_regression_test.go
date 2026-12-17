package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestGitActionUnbornAndRedaction(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git")
	}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run("init", "-b", "main")
	ws, err := a.Workspaces.Create("git", dir)
	if err != nil {
		t.Fatal(err)
	}
	stage := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		run("add", "config")
	}
	check := func(id string) {
		t.Helper()
		s, err := worktree.InspectConflicts(dir, nil)
		if err != nil || s.Branch == "" {
			t.Fatalf("%v %v", s, err)
		}
		if err := a.SaveGitRecipe(id, GitRecipe{Runtime: "index", Prompt: "{basePrompt}\n{stagedPatch}\n{patch}"}); err != nil {
			t.Fatal(err)
		}
		_, prompt, err := a.PrepareGitAction(ws.ID, id, nil, s, GitInput{Base: "main", Details: "Authorization: Bearer sampleDetails"})
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"sampleOld", "sampleNew", "sampleDetails", "samplePEM", "sampleToken", "sampleContext"} {
			if strings.Contains(prompt, secret) {
				t.Fatalf("%s leaked %s", id, secret)
			}
		}
		if !strings.Contains(prompt, "visible") || !strings.Contains(prompt, "已隐藏") {
			t.Fatal(prompt)
		}
	}
	stage("API_KEY='sampleOld'\nvisible\nsecret: sampleContext\n")
	if _, err := worktree.Available(dir); err == nil {
		t.Fatal("unborn repo accepted as worktree base")
	}
	check("commitMessage")
	run("commit", "-m", "base")
	run("switch", "-c", "topic")
	stage("\"apiKey\": \"sampleNew\"\nvisible\nsecret: sampleContext\n-----BEGIN PRIVATE KEY-----\nsamplePEM\n-----END PRIVATE KEY-----\n")
	check("commitMessage")
	run("commit", "-m", "token=sampleToken")
	check("pullRequest")
}

func TestGitNativeModel(t *testing.T) {
	for _, tc := range []struct{ kind, first, want string }{
		{"codex-native", "app-server", `-c model="example-1"`},
		{"claude-code-native", "-p", "--model example-1"},
	} {
		a := &App{}
		ctx := withTask(t.Context(), &tasks.Task{GitAction: "commitMessage", GitModel: "example-1"})
		pick, err := a.gitModel(ctx, "", true)
		if err != nil || pick == nil {
			t.Fatal(err)
		}
		bin := filepath.Join(t.TempDir(), "cli")
		env, err := gitNativeLaunch(runtimeCmd{kind: tc.kind, botModel: pick}, []string{"PRECINCT_RUNTIME_BIN=" + bin})
		if err != nil || envValue(env, gitNativeBin) != bin || envValue(env, "PRECINCT_RUNTIME_BIN") == bin {
			t.Fatal(env, err)
		}
		args, err := gitCLIArgs(envValue(env, gitNativeKind), envValue(env, gitNativeModel), []string{tc.first, "keep"})
		if err != nil || strings.Join(args, " ") != tc.first+" keep "+tc.want {
			t.Fatal(args, err)
		}
		if _, err := gitCLIArgs(tc.kind, "evil\"\nother=1", []string{tc.first}); err == nil {
			t.Fatal("bad model accepted")
		}
	}
	entry, err := gitNodeEntry(filepath.Join("bin", "codex.cmd"), []byte(`"%_prog%" "%dp0%\node_modules\codex\cli.js" %*`))
	if err != nil || entry != filepath.Join("bin", "node_modules", "codex", "cli.js") {
		t.Fatal(entry, err)
	}
}
