//go:build darwin

package ports

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestDarwinFoldersSurviveAVanishedProcess: a listener that exits between the
// two lsof runs makes the second exit 1; the others keep their folders.
func TestDarwinFoldersSurviveAVanishedProcess(t *testing.T) {
	gone := exec.Command("/usr/bin/true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		t.Fatal(err)
	}
	cwds, ok := darwinFolders(context.Background(), []int{os.Getpid(), gone.Process.Pid})
	if !ok || cwds[os.Getpid()] != wd {
		t.Fatalf("ok=%v, folders %v; want %s for %d", ok, cwds, wd, os.Getpid())
	}
}
