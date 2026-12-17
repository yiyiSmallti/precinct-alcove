package proctree

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

// TestNoWindow: a program started with NoWindow has no console window.
func TestNoWindow(t *testing.T) {
	if os.Getenv("NOWINDOW_CHILD") != "" {
		if hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call(); hwnd != 0 {
			os.Exit(3)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestNoWindow$")
	cmd.Env = append(os.Environ(), "NOWINDOW_CHILD=1")
	OwnProcessGroup(cmd)
	NoWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the program has a console window, or failed: %v %s", err, out)
	}
}
