//go:build windows

package app

import (
	"context"
	"testing"
)

// cmd.exe does not understand Go's \" escaping; a quoted program path must be
// passed in cmd.exe's own /S /C "…" form.
func TestAutomationPrecheckWindowsQuotes(t *testing.T) {
	const script = `"C:\Program Files\Git\bin\git.exe" diff --quiet`
	cmd := autoPrecheckCommand(context.Background(), script)
	want := `cmd.exe /D /S /C ""C:\Program Files\Git\bin\git.exe" diff --quiet"`
	got := ""
	if cmd.SysProcAttr != nil {
		got = cmd.SysProcAttr.CmdLine
	}
	if got != want {
		t.Fatalf("cmd line %q, want %q", got, want)
	}
}
