package fileops

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// MaxExternalEditors is how many editors "用…打开" lists, as in Orca.
const MaxExternalEditors = 8

// ExternalEditor is an editor files open in. Command is a program, by name or
// path, and any arguments for it; {file}, {line} and {col} in them stand for
// what is opened.
type ExternalEditor struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Command string `json:"command"`
}

// LaunchTarget is a file, at a line from 1 if not 0, or a folder to open.
type LaunchTarget struct {
	Path   string
	Line   int
	Column int
	IsDir  bool
}

// BuiltinEditors are the editors there are until the user changes them.
func BuiltinEditors() []ExternalEditor {
	return []ExternalEditor{
		{ID: "vscode", Label: "VS Code", Command: "code"},
		{ID: "cursor", Label: "Cursor", Command: "cursor"},
		{ID: "zed", Label: "Zed", Command: "zed"},
	}
}

// EffectiveEditors returns the editors of configured that can be used, or the
// builtin ones when there are none.
func EffectiveEditors(configured []ExternalEditor) []ExternalEditor {
	var out []ExternalEditor
	seen := map[string]bool{}
	for _, ed := range configured {
		ed.Label, ed.Command = strings.TrimSpace(ed.Label), strings.TrimSpace(ed.Command)
		if ed.ID == "" || ed.Label == "" || seen[ed.ID] || ValidateEditorCommand(ed.Command) != nil {
			continue
		}
		seen[ed.ID] = true
		if out = append(out, ed); len(out) == MaxExternalEditors {
			break
		}
	}
	if len(out) == 0 {
		return BuiltinEditors()
	}
	return out
}

// DefaultEditor returns the editor of configured with id, or the first.
func DefaultEditor(configured []ExternalEditor, id string) ExternalEditor {
	list := EffectiveEditors(configured)
	for _, ed := range list {
		if ed.ID == id {
			return ed
		}
	}
	return list[0]
}

// ValidateEditorCommand reports why command cannot open files.
func ValidateEditorCommand(command string) error {
	if strings.ContainsAny(command, "\n\r\x00") {
		return errors.New("命令只能有一行")
	}
	exe, _, err := parseEditorCommand(command)
	if err != nil {
		return err
	}
	if editorKind(exe) == "terminal" {
		return errors.New("这是在终端里用的编辑器，不能从这里打开；请填有窗口的编辑器")
	}
	return nil
}

// parseEditorCommand splits command into its program and arguments. A command
// that is the path of a program as a whole, spaces and all, is only that.
func parseEditorCommand(command string) (exe string, args []string, err error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", nil, errors.New("没有填编辑器命令")
	}
	if whole := expandHome(stripMatchingQuotes(command)); strings.ContainsAny(whole, `/\`) && isFile(whole) {
		return whole, nil, nil
	}
	words, err := splitWords(command)
	if err != nil {
		return "", nil, err
	}
	if len(words) == 0 || words[0] == "" {
		return "", nil, errors.New("没有填编辑器命令")
	}
	return expandHome(words[0]), words[1:], nil
}

// expandHome makes "~/" at the start of the user's command their home folder.
func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

// editorKind tells how the program at exe is given a line.
func editorKind(exe string) string {
	slashed := strings.ToLower(strings.ReplaceAll(exe, `\`, "/"))
	base := slashed[strings.LastIndex(slashed, "/")+1:]
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, ext)
	}
	switch base {
	case "code", "code-insiders", "codium", "vscodium", "cursor", "windsurf":
		return "goto"
	case "zed", "zeditor", "subl", "sublime_text":
		return "suffix"
	case "cli":
		if strings.Contains(slashed, "/zed") {
			return "suffix"
		}
	case "idea", "idea64", "goland", "goland64", "webstorm", "webstorm64", "pycharm", "pycharm64", "clion", "clion64", "rider", "rider64", "rustrover", "rustrover64", "phpstorm", "phpstorm64", "rubymine", "rubymine64", "datagrip", "datagrip64":
		return "jetbrains"
	case "vi", "vim", "nvim", "nano", "emacsclient", "hx", "micro":
		return "terminal"
	}
	return ""
}

// DetectEditor returns the program command runs, as it is found on this
// computer.
func DetectEditor(command string) (string, bool) {
	exe, _, err := parseEditorCommand(command)
	if err != nil {
		return "", false
	}
	return findProgram(runtime.GOOS, exe)
}

func findProgram(goos, exe string) (string, bool) {
	if strings.ContainsAny(exe, `/\`) {
		return exe, filepath.IsAbs(exe) && isFile(exe)
	}
	if p, err := exec.LookPath(exe); err == nil && filepath.IsAbs(p) {
		return p, true
	}
	for _, p := range bundledEditorCandidates(goos, exe) {
		if isFile(p) {
			return p, true
		}
	}
	return "", false
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func bundledEditorCandidates(goos, cmd string) []string {
	home, _ := os.UserHomeDir()
	lower := strings.ToLower(cmd)
	var out []string

	switch goos {
	case "darwin":
		for _, binDir := range []string{
			"/opt/homebrew/bin",
			"/usr/local/bin",
			filepath.Join(home, ".local", "bin"),
		} {
			if binDir != "" {
				out = append(out, filepath.Join(binDir, cmd))
			}
		}
		appDirs := []string{"/Applications"}
		if home != "" {
			appDirs = append(appDirs, filepath.Join(home, "Applications"))
		}
		for _, ad := range appDirs {
			switch lower {
			case "code":
				out = append(out, filepath.Join(ad, "Visual Studio Code.app", "Contents", "Resources", "app", "bin", "code"))
			case "code-insiders":
				out = append(out, filepath.Join(ad, "Visual Studio Code - Insiders.app", "Contents", "Resources", "app", "bin", "code"))
			case "cursor":
				out = append(out, filepath.Join(ad, "Cursor.app", "Contents", "Resources", "app", "bin", "cursor"))
			case "zed":
				out = append(out,
					filepath.Join(ad, "Zed.app", "Contents", "MacOS", "cli"),
					filepath.Join(ad, "Zed Preview.app", "Contents", "MacOS", "cli"),
					filepath.Join(ad, "Zed Nightly.app", "Contents", "MacOS", "cli"),
				)
			}
		}
	case "windows":
		localApp := os.Getenv("LOCALAPPDATA")
		progFiles := os.Getenv("ProgramFiles")
		switch lower {
		case "code":
			if localApp != "" {
				out = append(out, filepath.Join(localApp, "Programs", "Microsoft VS Code", "bin", "code.cmd"))
			}
			if progFiles != "" {
				out = append(out, filepath.Join(progFiles, "Microsoft VS Code", "bin", "code.cmd"))
			}
		case "code-insiders":
			if localApp != "" {
				out = append(out, filepath.Join(localApp, "Programs", "Microsoft VS Code Insiders", "bin", "code-insiders.cmd"))
			}
		case "cursor":
			if localApp != "" {
				out = append(out,
					filepath.Join(localApp, "Programs", "cursor", "resources", "app", "bin", "cursor.cmd"),
					filepath.Join(localApp, "Programs", "Cursor", "resources", "app", "bin", "cursor.cmd"),
				)
			}
		case "zed":
			if localApp != "" {
				out = append(out,
					filepath.Join(localApp, "Programs", "Zed", "bin", "zed.exe"),
					filepath.Join(localApp, "Zed", "zed.exe"),
				)
			}
		}
	default:
		for _, binDir := range []string{
			"/usr/local/bin",
			"/usr/bin",
			"/snap/bin",
			filepath.Join(home, ".local", "bin"),
		} {
			if binDir != "" {
				out = append(out, filepath.Join(binDir, cmd))
			}
		}
	}
	return out
}

// Invocation is a program to start. RawArgs is the rest of the command line
// on Windows where the usual quoting does not do.
type Invocation struct {
	Exe     string
	Args    []string
	RawArgs string
}

// BuildLaunch works out how ed, whose program is at found, opens target.
func BuildLaunch(goos string, ed ExternalEditor, found string, target LaunchTarget) (Invocation, error) {
	if target.Path == "" {
		return Invocation{}, errors.New("没有要打开的文件")
	}
	exe, rest, err := parseEditorCommand(ed.Command)
	if err != nil {
		return Invocation{}, err
	}
	inv := Invocation{Exe: found}
	if strings.Contains(strings.Join(rest, " "), "{file}") {
		r := strings.NewReplacer("{file}", target.Path, "{line}", strconv.Itoa(max(target.Line, 1)), "{col}", strconv.Itoa(max(target.Column, 1)))
		for _, a := range rest {
			inv.Args = append(inv.Args, r.Replace(a))
		}
	} else {
		inv.Args = append(rest[:len(rest):len(rest)], placeArgs(editorKind(exe), target)...)
	}
	if goos != "windows" {
		return inv, nil
	}
	if low := strings.ToLower(found); !strings.HasSuffix(low, ".cmd") && !strings.HasSuffix(low, ".bat") {
		return inv, nil
	}
	// A batch file runs in cmd.exe, where a file named "a&b" would be a
	// command were it not in quotes. Nothing keeps % from being a variable.
	line := `"` + found + `"`
	for _, a := range inv.Args {
		if strings.ContainsAny(a, "%\"\r\n") {
			return Invocation{}, errors.New("路径里有 % 或引号，不能这样打开；请在设置里把编辑器命令换成它的 .exe")
		}
		line += ` "` + a + `"`
	}
	return Invocation{Exe: "cmd.exe", RawArgs: `/d /v:off /s /c "` + line + `"`}, nil
}

func placeArgs(kind string, t LaunchTarget) []string {
	if t.IsDir || t.Line <= 0 {
		return []string{t.Path}
	}
	at := fmt.Sprintf("%s:%d", t.Path, t.Line)
	if t.Column > 0 {
		at += ":" + strconv.Itoa(t.Column)
	}
	switch kind {
	case "goto":
		return []string{"--goto", at}
	case "suffix":
		return []string{at}
	case "jetbrains":
		return []string{"--line", strconv.Itoa(t.Line), t.Path}
	}
	// An editor not known gets no line rather than a file name it would not
	// find; {line} in its command gives it one.
	return []string{t.Path}
}

// Launch opens target in ed. It waits a moment for an editor that fails at
// once, so call it off the UI thread.
func Launch(ed ExternalEditor, target LaunchTarget) error {
	if err := ValidateEditorCommand(ed.Command); err != nil {
		return err
	}
	found, ok := DetectEditor(ed.Command)
	if !ok {
		return fmt.Errorf("没有找到「%s」（%s）。装好它，或者到设置里改它的命令", ed.Label, ed.Command)
	}
	if direct := windowsProgram(found); direct != "" {
		found = direct
	}
	inv, err := BuildLaunch(runtime.GOOS, ed, found, target)
	if err != nil {
		return err
	}
	cmd := exec.Command(inv.Exe, inv.Args...)
	setCommandLine(cmd, inv.RawArgs)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("没能打开「%s」：%w", ed.Label, err)
	}
	// It is waited for until it ends, which for an editor that is its own
	// program is when the user quits it.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("「%s」没有打开：%w", ed.Label, err)
		}
	case <-time.After(1500 * time.Millisecond):
	}
	return nil
}

// windowsProgram returns the editor a VS Code or Cursor command script on
// Windows starts, which takes the same arguments without cmd.exe between.
func windowsProgram(script string) string {
	dir, name := filepath.Split(script)
	var p string
	switch strings.ToLower(name) {
	case "code.cmd":
		p = filepath.Join(dir, "..", "Code.exe")
	case "code-insiders.cmd":
		p = filepath.Join(dir, "..", "Code - Insiders.exe")
	case "cursor.cmd":
		p = filepath.Join(dir, "..", "..", "..", "Cursor.exe")
	default:
		return ""
	}
	if !isFile(p) {
		return ""
	}
	return p
}

func stripMatchingQuotes(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// splitWords splits s at spaces outside quotes. A backslash is only itself,
// as in paths on Windows.
func splitWords(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	word := false
	for _, c := range s {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(c)
		case c == '"' || c == '\'':
			quote, word = c, true
		case c == ' ' || c == '\t':
			if word {
				out = append(out, cur.String())
				cur.Reset()
				word = false
			}
		default:
			cur.WriteRune(c)
			word = true
		}
	}
	if quote != 0 {
		return nil, errors.New("命令里的引号没有成对")
	}
	if word {
		out = append(out, cur.String())
	}
	return out, nil
}
