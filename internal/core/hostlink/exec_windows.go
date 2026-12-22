package hostlink

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideWindow keeps a console program from flashing a window over Alcove.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// sshBinary prefers the ssh on PATH (Git's included), then the system's.
func sshBinary() string { return system32("ssh.exe", `OpenSSH\ssh.exe`) }
func wslBinary() string { return system32("wsl.exe", "wsl.exe") }

func system32(name, rel string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if dir, err := windows.GetSystemDirectory(); err == nil {
		if p := filepath.Join(dir, rel); fileExists(p) {
			return p
		}
	}
	return name
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
