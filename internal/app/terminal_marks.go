package app

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// MarkedConn is progstatus.MarkedConn, which the terminal daemon uses too.
type MarkedConn = progstatus.MarkedConn

// TerminalShellKind is the shell a login-shell session runs where that
// changes how commands are typed into it: "cmd", or "".
func TerminalShellKind(program string, p termconfig.Config) string {
	return terminalShellKind(runtime.GOOS, program, p)
}

func terminalShellKind(goos, program string, p termconfig.Config) string {
	if goos == "windows" && program == termsess.Shell && p.Shell == "cmd" {
		return "cmd"
	}
	return ""
}

// TerminalEnv is what a session adds to its program's environment.
func TerminalEnv(l termsess.Launch, p termconfig.Config) []string {
	env := l.Env()
	if l.Program == termsess.Shell && runtime.GOOS == "windows" {
		_, set := os.LookupEnv("PS0")
		env = append(env, windowsShellEnv(p.Shell, set, os.Getenv("WSLENV"))...)
	}
	return env
}

// windowsShellEnv has bash (4.4 and later, in Git Bash and WSL) report each
// command as it starts, with the prompt bash draws at that moment. One the
// user set stays theirs.
func windowsShellEnv(shell string, set bool, wslenv string) []string {
	if set || shell != "Git Bash" && shell != "WSL" {
		return nil
	}
	env := []string{`PS0=\e]777;notify;` + termmarks.TitleHistory + `;$(HISTTIMEFORMAT= history 1 | base64 -w0)\a`}
	if shell == "WSL" {
		share := "PS0/u"
		if wslenv != "" {
			share = wslenv + ":" + share
		}
		env = append(env, "WSLENV="+share)
	}
	return env
}

// powerShellMarks has PowerShell report each command as its line editor
// takes it. It wraps the function the console host reads lines with, after
// the user's profile, and leaves a constrained session alone.
const powerShellMarks = `if ($ExecutionContext.SessionState.LanguageMode -eq 'FullLanguage' -and $null -ne $function:PSConsoleHostReadLine -and $null -eq $Global:__AlcoveReadLine) {
$Global:__AlcoveReadLine = $function:PSConsoleHostReadLine
function Global:PSConsoleHostReadLine {
$commandLine = $Global:__AlcoveReadLine.Invoke()
try { [Console]::Write("$([char]27)]777;notify;` + termmarks.TitleCommand + `;$([Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes("$commandLine")))$([char]7)") } catch {}
return $commandLine
}
}`

// instrumentPowerShell adds powerShellMarks to a command line that starts an
// interactive PowerShell: one ending in -Command and a script, as
// termsess.Launch makes, or one without a script.
func instrumentPowerShell(argv []string) []string {
	script := powerShellMarks
	if n := len(argv); n > 2 && argv[n-2] == "-Command" {
		script = argv[n-1] + "\n" + script
		argv = argv[:n-2]
	} else {
		argv = append(argv[:n:n], "-NoExit")
	}
	// Encoded, so that no layer of quoting on the way changes it.
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return append(argv[:len(argv):len(argv)], "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
}

func isPowerShell(path string) bool {
	name := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, "/")))
	name = strings.TrimSuffix(name, ".exe")
	return name == "powershell" || name == "pwsh"
}
