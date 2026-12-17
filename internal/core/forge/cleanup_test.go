//go:build !windows

package forge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSpaceGitHubOpenBranch(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "git@github.com:example/repo.git"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	bin := filepath.Join(dir, "fake-gh")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
[ "$*" = "pr list --repo example/repo --state open --head alcove/task --limit 1 --json number" ] || exit 2
printf '%s' "$FAKE_RESPONSE"
`), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data         string
		open, failed bool
	}{
		{`[{"number":32}]`, true, false}, {"[]", false, false}, {"null", false, true}, {"bad", false, true},
	} {
		o := Options{GitHubCLI: func(context.Context) (string, []string) { return bin, []string{"FAKE_RESPONSE=" + tc.data} }}
		open, err := OpenBranchPR(context.Background(), dir, "alcove/task", o)
		if open != tc.open || (err != nil) != tc.failed {
			t.Fatalf("%s: open=%t err=%v", tc.data, open, err)
		}
	}
	if _, err := OpenBranchPR(context.Background(), dir, "alcove/task", Options{}); err == nil {
		t.Fatal("missing gh counted as no PR")
	}
}
