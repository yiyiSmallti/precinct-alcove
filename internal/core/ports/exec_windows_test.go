//go:build windows

package ports

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestScanCommandsOpenNoConsole(t *testing.T) {
	cmd := exec.Command("netstat.exe")
	hideConsole(cmd)
	if a := cmd.SysProcAttr; a == nil || !a.HideWindow || a.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("attributes %+v", cmd.SysProcAttr)
	}
}
