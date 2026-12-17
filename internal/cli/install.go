package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// shimMark is on every command file Alcove wrote; one without it is
// someone else's and is never replaced or removed.
const shimMark = "alcove-cli-shim"

// Installer puts the alcove command on the user's PATH: a small file that
// runs the app's own executable, in a folder of the user's.
type Installer struct {
	Exe   string // the app's executable
	Home  string
	PATH  string // as the user's login shell has it
	Shell string // $SHELL
	// Backups is where the old value of what Install edits is kept.
	Backups string
}

// Install states.
const (
	NotInstalled = "not_installed"
	Installed    = "installed"
	Stale        = "stale"    // ours, but runs another copy of the app
	Conflict     = "conflict" // another program's alcove is there
)

// InstallStatus is where the command is.
type InstallStatus struct {
	State  string `json:"state"`
	Path   string `json:"path"`
	OnPath bool   `json:"onPath"` // its folder is on the PATH, at least of programs started from now on
	// Edits is the file or setting Install adds the folder to, "" when it
	// is on the PATH already.
	Edits string `json:"edits,omitempty"`
}

// SystemInstaller is the one for this user and app.
func SystemInstaller(data, path string) (*Installer, error) {
	exe, err := appExe()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &Installer{Exe: exe, Home: home, PATH: path, Shell: os.Getenv("SHELL"), Backups: filepath.Join(data, "backups")}, nil
}

// appExe is the executable a command kept for later runs: an AppImage is
// itself, not what it unpacked to for now.
func appExe() (string, error) {
	if p := os.Getenv("APPIMAGE"); p != "" && runtime.GOOS == "linux" {
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		return "", errors.New("先把 Alcove 移到「应用程序」文件夹，重新打开后再装")
	}
	return exe, nil
}

func (in *Installer) dir() string {
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "AlcoveCLI")
		}
		return filepath.Join(in.Home, "AppData", "Local", "AlcoveCLI")
	}
	return filepath.Join(in.Home, ".local", "bin")
}

func (in *Installer) onPath() bool {
	return in.configured() || slices.ContainsFunc(filepath.SplitList(in.PATH), func(p string) bool {
		a, b := filepath.Clean(p), filepath.Clean(in.dir())
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	})
}

// Status looks; it changes nothing.
func (in *Installer) Status() (InstallStatus, error) {
	st := InstallStatus{State: NotInstalled, Path: filepath.Join(in.dir(), shimName), OnPath: in.onPath()}
	if !st.OnPath {
		st.Edits = in.pathSetting()
	}
	b, err := os.ReadFile(st.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if _, err := os.Lstat(st.Path); err == nil {
			st.State = Conflict // a link to something gone
		}
		return st, nil
	case err != nil:
		return st, err
	case !bytes.Contains(b, []byte(shimMark)):
		st.State = Conflict
	case bytes.Equal(b, shim(in.Exe, "")):
		st.State = Installed
	default:
		st.State = Stale
	}
	return st, nil
}

// Install writes the command and, when its folder is not on the PATH, adds
// it there, keeping a copy of what it edits.
func (in *Installer) Install() (InstallStatus, error) {
	st, err := in.Status()
	if err != nil {
		return st, err
	}
	if st.State == Conflict {
		return st, &Error{Code: "conflict", Message: st.Path + " 是别的程序的命令，Alcove 不会覆盖它", Next: "不再需要它的话，先自己删掉再装。"}
	}
	for name, content := range shims(in.Exe, "") {
		if err := writeShim(filepath.Join(in.dir(), name), content); err != nil {
			return st, err
		}
	}
	if !st.OnPath {
		if err := in.addToPath(); err != nil {
			return st, fmt.Errorf("命令装好了，但没能把 %s 加到 PATH：%w", in.dir(), err)
		}
	}
	return in.Status()
}

// Uninstall removes what Install wrote. The PATH entry stays on Unix: the
// folder is a common one, others may use it by now.
func (in *Installer) Uninstall() (InstallStatus, error) {
	st, err := in.Status()
	if err != nil || st.State == NotInstalled {
		return st, err
	}
	if st.State == Conflict {
		return st, &Error{Code: "conflict", Message: st.Path + " 不是 Alcove 装的，不会动它"}
	}
	for name := range shims(in.Exe, "") {
		path := filepath.Join(in.dir(), name)
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(shimMark)) {
			if err := os.Remove(path); err != nil {
				return st, err
			}
		}
	}
	if err := in.removeFromPath(); err != nil {
		return st, err
	}
	return in.Status()
}

func writeShim(path string, content []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) {
		return nil
	} else if err == nil && !bytes.Contains(old, []byte(shimMark)) {
		return &Error{Code: "conflict", Message: path + " 是别的程序的文件，Alcove 不会覆盖它"}
	}
	return fsutil.WriteFile(path, content, 0o755)
}

// WriteShims keeps the command agents are told of, which always reaches
// the Alcove that started them, and returns its path.
func WriteShims(data string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	for name, content := range shims(exe, data) {
		if err := writeShim(filepath.Join(filepath.Dir(ShimPath(data)), name), content); err != nil {
			return "", err
		}
	}
	return ShimPath(data), nil
}

// shim is the main command file's content.
func shim(exe, data string) []byte { return shims(exe, data)[shimName] }

func shShim(exe, data string) []byte {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	b := "#!/bin/sh\n# " + shimMark + "\n"
	if data != "" {
		b += "ALCOVE_DATA_DIR=" + q(data) + "\nexport ALCOVE_DATA_DIR\n"
	}
	return []byte(b + "exec " + q(exe) + " \"$@\"\n")
}

func installer(e *Env) (*Installer, error) {
	in, err := SystemInstaller(e.Data, e.Getenv("PATH"))
	if err == nil && e.Exe != "" {
		in.Exe = e.Exe
	}
	return in, err
}

func localCLIStatus(_ context.Context, e *Env, _ Call) (any, error) {
	in, err := installer(e)
	if err != nil {
		return nil, err
	}
	return in.Status()
}

func localCLIInstall(_ context.Context, e *Env, _ Call) (any, error) {
	in, err := installer(e)
	if err != nil {
		return nil, err
	}
	return in.Install()
}

func localCLIUninstall(_ context.Context, e *Env, _ Call) (any, error) {
	in, err := installer(e)
	if err != nil {
		return nil, err
	}
	return in.Uninstall()
}
