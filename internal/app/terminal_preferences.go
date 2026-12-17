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
			instrumentShell(&l, p.HistoryDir(l.Dir))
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
//
// history, when set, is the folder the shell keeps its history in instead
// of the user's own file. bash and fish take it from the environment; zsh
// after the user's startup files, which commonly set HISTFILE.
func instrumentShell(l *termsess.Launch, history string) {
	sh := l.LoginShell
	if sh == "" {
		sh = termsess.LoginShell()
	}
	var env []string
	switch filepath.Base(sh) {
	case "bash":
		if _, set := os.LookupEnv("PS0"); !set {
			env = append(env, "PS0=\x1b]133;C\x07")
		}
		if history != "" {
			env = append(env, "HISTFILE="+filepath.Join(history, "bash_history"))
		}
	case "fish":
		if history != "" {
			env = append(env, "fish_history=alcove_"+filepath.Base(history))
		}
	case "zsh":
		if l.SettingsFile == "" || !filepath.IsAbs(l.SettingsFile) {
			return
		}
		dir := filepath.Join(filepath.Dir(l.SettingsFile), "shell-integration")
		if err := fsutil.WriteFile(filepath.Join(dir, ".zshenv"), []byte(terminalZshEnv), 0600); err != nil {
			return
		}
		env = append(env, "ZDOTDIR="+dir)
		if original, ok := os.LookupEnv("ZDOTDIR"); ok {
			env = append(env, "ALCOVE_ORIGINAL_ZDOTDIR="+original)
		}
		if history != "" {
			env = append(env, "ALCOVE_HISTFILE="+filepath.Join(history, "zsh_history"))
		}
	}
	if len(env) > 0 {
		l.Argv = append(append([]string{"/usr/bin/env"}, env...), sh, "-l")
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
  if [[ -n "${ALCOVE_HISTFILE-}" ]]; then
    typeset -g __alcove_histfile="$ALCOVE_HISTFILE"
    __alcove_scope_history() {
      precmd_functions=(${precmd_functions:#__alcove_scope_history})
      builtin fc -p "$__alcove_histfile"
      unset __alcove_histfile
    }
    precmd_functions+=(__alcove_scope_history)
  fi
fi
unset ALCOVE_HISTFILE
`
