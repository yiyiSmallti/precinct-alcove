//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const shimName = "alcove"

func shims(exe, data string) map[string][]byte {
	return map[string][]byte{shimName: shShim(exe, data)}
}

const pathMark = "# 由 Alcove 添加：alcove 命令"

// pathSetting is the startup file of the user's login shell.
func (in *Installer) pathSetting() string {
	switch filepath.Base(in.Shell) {
	case "zsh":
		return filepath.Join(in.Home, ".zprofile")
	case "fish":
		return filepath.Join(in.Home, ".config", "fish", "conf.d", "alcove.fish")
	case "bash":
		// bash reads the first of these that is there.
		for _, name := range []string{".bash_profile", ".bash_login"} {
			if p := filepath.Join(in.Home, name); exists(p) {
				return p
			}
		}
	}
	return filepath.Join(in.Home, ".profile")
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// configured: Install added the folder before.
func (in *Installer) configured() bool {
	b, err := os.ReadFile(in.pathSetting())
	return err == nil && bytes.Contains(b, []byte(pathMark))
}

func (in *Installer) addToPath() error {
	file := in.pathSetting()
	// A link (dotfiles kept elsewhere) is edited where it leads.
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if bytes.Contains(old, []byte(pathMark)) {
		return nil
	}
	mode := os.FileMode(0o644)
	if err == nil {
		if fi, err := os.Stat(file); err == nil {
			mode = fi.Mode().Perm()
		}
		backup := filepath.Join(in.Backups, filepath.Base(file)+"."+time.Now().Format("20060102-150405"))
		if err := fsutil.WriteFile(backup, old, 0o600); err != nil {
			return err
		}
	}
	line := "export PATH=\"$HOME/.local/bin:$PATH\""
	if strings.HasSuffix(file, ".fish") {
		line = "fish_add_path \"$HOME/.local/bin\""
	}
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		old = append(old, '\n')
	}
	return fsutil.WriteFile(file, append(old, []byte(pathMark+"\n"+line+"\n")...), mode)
}

func (in *Installer) removeFromPath() error { return nil }

// launchApp starts the app on its own, behind other windows on macOS.
func launchApp(exe string) error {
	c := exec.Command(exe)
	if app, _, ok := strings.Cut(exe, ".app/Contents/MacOS/"); ok && os.Getenv("ALCOVE_DATA_DIR") == "" {
		c = exec.Command("/usr/bin/open", "-g", app+".app")
	}
	c.Env = appEnv()
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
