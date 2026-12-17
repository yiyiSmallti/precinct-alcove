package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func (a *App) TerminalPreferences() (termconfig.Config, error) { return termconfig.Read(a.Layout.Root) }

// Keep the login shell's environment filtering and the Agent launcher.
// On Windows PowerShell removes private variables before invoking a child.
func TerminalCommand(l termsess.Launch, p termconfig.Config) []string {
	if l.Program == termsess.Shell {
		if runtime.GOOS == "windows" {
			l.Argv = windowsShell(p.Shell, l.Dir)
			if l.Argv == nil {
				return instrumentPowerShell(l.Command())
			}
			if isPowerShell(l.Argv[0]) {
				l.Argv = instrumentPowerShell(l.Argv)
			}
		} else {
			l.LoginShell = p.Shell
			instrumentShell(&l)
		}
	}
	return l.Command()
}

func windowsShell(choice, dir string) []string {
	switch choice {
	case "cmd":
		return []string{"cmd.exe"}
	case "WSL":
		return []string{"wsl.exe", "--cd", dir}
	case "Git Bash":
		var roots []string
		if git, err := exec.LookPath("git.exe"); err == nil {
			roots = append(roots, filepath.Dir(filepath.Dir(git)))
		}
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if root := os.Getenv(key); root != "" {
				if key == "LocalAppData" {
					root = filepath.Join(root, "Programs")
				}
				roots = append(roots, filepath.Join(root, "Git"))
			}
		}
		for _, root := range roots {
			bash := filepath.Join(root, "bin", "bash.exe")
			if info, err := os.Stat(bash); err == nil && !info.IsDir() {
				return []string{bash, "--login", "-i"}
			}
		}
		return []string{`C:\Program Files\Git\bin\bash.exe`, "--login", "-i"}
	case "PowerShell":
		if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
			return []string{pwsh, "-NoLogo"}
		}
	}
	return nil
}

// Shell startup is scoped to one interactive PTY. The login process still
// goes through Launch.Command (including its env -u list). No user startup
// file is edited. Bash 4.4+ expands PS0 immediately before each command.
func instrumentShell(l *termsess.Launch) {
	sh := l.LoginShell
	if sh == "" {
		sh = termsess.LoginShell()
	}
	switch filepath.Base(sh) {
	case "bash":
		if _, set := os.LookupEnv("PS0"); !set {
			l.Argv = []string{"/usr/bin/env", "PS0=\x1b]133;C\x07", sh, "-l"}
		}
	case "zsh":
		if l.SettingsFile == "" || !filepath.IsAbs(l.SettingsFile) {
			return
		}
		dir := filepath.Join(filepath.Dir(l.SettingsFile), "shell-integration")
		if err := fsutil.WriteFile(filepath.Join(dir, ".zshenv"), []byte(terminalZshEnv), 0600); err != nil {
			return
		}
		args := []string{"/usr/bin/env", "ZDOTDIR=" + dir}
		if original, ok := os.LookupEnv("ZDOTDIR"); ok {
			args = append(args, "ALCOVE_ORIGINAL_ZDOTDIR="+original)
		}
		l.Argv = append(args, sh, "-l")
	}
}

// Hand back ZDOTDIR before loading the user's startup files. Only the
// interactive shell gets these hooks; nested shells inherit normal paths.
const terminalZshEnv = `
if (( ${+ALCOVE_ORIGINAL_ZDOTDIR} )); then
  export ZDOTDIR="$ALCOVE_ORIGINAL_ZDOTDIR"
  unset ALCOVE_ORIGINAL_ZDOTDIR
else
  unset ZDOTDIR
fi
if [[ -r "${ZDOTDIR-$HOME}/.zshenv" ]]; then
  source "${ZDOTDIR-$HOME}/.zshenv"
fi
if [[ -o interactive ]]; then
  __alcove_before_command() { builtin printf '\033]133;C\007' }
  __alcove_before_prompt() {
    local result=$?
    if [[ "$PWD" != *[[:cntrl:]]* ]]; then
      builtin printf '\033]7;file://%s\007' "${PWD//\%/%25}"
    fi
    builtin printf '\033]133;D;%d\007\033]133;A\007' "$result"
  }
  preexec_functions+=(__alcove_before_command)
  precmd_functions+=(__alcove_before_prompt)
fi
`
