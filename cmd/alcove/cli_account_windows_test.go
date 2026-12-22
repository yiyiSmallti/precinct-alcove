//go:build windows

package main

import (
	"os/exec"
	"testing"
)

func TestHideConsoleWindow(t *testing.T) {
	cmd := exec.Command("cmd.exe")
	hideConsoleWindow(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatal("console window not hidden")
	}
}
