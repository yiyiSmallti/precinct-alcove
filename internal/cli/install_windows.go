//go:build windows

package cli

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// shimName is a batch file: cmd.exe and PowerShell wait for what a batch
// file runs, while they leave a windowed program like Alcove to itself.
const shimName = "alcove.cmd"

func shims(exe, data string) map[string][]byte {
	q := func(s string) string { return strings.ReplaceAll(s, "%", "%%") }
	b := "@echo off\r\nrem " + shimMark + "\r\nsetlocal\r\nchcp 65001 >nul\r\n"
	if data != "" {
		b += `set "ALCOVE_DATA_DIR=` + q(data) + "\"\r\n"
	}
	b += `"` + q(exe) + "\" %*\r\n"
	// Git Bash runs the one without a suffix.
	return map[string][]byte{shimName: []byte(b), "alcove": shShim(filepath.ToSlash(exe), data)}
}

func (in *Installer) pathSetting() string { return "用户环境变量 Path" }

// configured: the user's Path has the folder, also when this process
// started before it did.
func (in *Installer) configured() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("Path")
	list := strings.Split(v, ";")
	return err == nil && len(in.without(list)) < len(strings.FieldsFunc(v, func(r rune) bool { return r == ';' }))
}

// editPath changes the user's Path, keeping its type and the old value.
func (in *Installer) editPath(fn func([]string) []string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	old, typ, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		old, typ = "", registry.EXPAND_SZ
	} else if err != nil {
		return err
	}
	next := strings.Join(fn(strings.Split(old, ";")), ";")
	if next == old {
		return nil
	}
	if err := fsutil.WriteFile(filepath.Join(in.Backups, "Path."+time.Now().Format("20060102-150405")+".txt"), []byte(old), 0o600); err != nil {
		return err
	}
	if typ == registry.SZ {
		err = k.SetStringValue("Path", next)
	} else {
		err = k.SetExpandStringValue("Path", next)
	}
	if err != nil {
		return err
	}
	// Programs started from now on see it without a new sign-in.
	name, _ := windows.UTF16PtrFromString("Environment")
	const broadcast, settingChange, abortIfHung = 0xffff, 0x1a, 2
	windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(broadcast, settingChange, 0, uintptr(unsafe.Pointer(name)), abortIfHung, 2000, 0)
	return nil
}

func (in *Installer) without(list []string) (out []string) {
	for _, p := range list {
		if p != "" && !strings.EqualFold(filepath.Clean(p), filepath.Clean(in.dir())) {
			out = append(out, p)
		}
	}
	return out
}

func (in *Installer) addToPath() error {
	return in.editPath(func(list []string) []string { return append(in.without(list), in.dir()) })
}

func (in *Installer) removeFromPath() error { return in.editPath(in.without) }

func launchApp(exe string) error {
	c := exec.Command(exe)
	c.Env = appEnv()
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
