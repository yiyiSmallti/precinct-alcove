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
)

const MaxExternalEditors = 8

// ExternalEditor is a user-configurable external editor entry ("用…打开").
type ExternalEditor struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Command string `json:"command"`
}

// LaunchTarget specifies a file or directory to open in an external editor,
// with optional 1-based line and column numbers.
type LaunchTarget struct {
	Path   string
	Line   int
	Column int
	IsDir  bool
}

// BuiltinEditors returns the built-in editor presets (default VS Code, plus
// Cursor and Zed).
func BuiltinEditors() []ExternalEditor {
	return []ExternalEditor{
		{ID: "vscode", Label: "VS Code", Command: "code"},
		{ID: "cursor", Label: "Cursor", Command: "cursor"},
		{ID: "zed", Label: "Zed", Command: "zed"},
	}
}

// EffectiveEditors returns the configured external editors, falling back to
// BuiltinEditors when none are saved yet.
func EffectiveEditors(configured []ExternalEditor) []ExternalEditor {
	if len(configured) == 0 {
		return BuiltinEditors()
	}
	out := make([]ExternalEditor, 0, len(configured))
	seen := map[string]bool{}
	for _, ed := range configured {
		ed.ID = strings.TrimSpace(ed.ID)
		ed.Label = strings.TrimSpace(ed.Label)
		ed.Command = strings.TrimSpace(ed.Command)
		if ed.ID == "" || ed.Label == "" || ed.Command == "" || seen[ed.ID] {
			continue
		}
		seen[ed.ID] = true
		out = append(out, ed)
		if len(out) >= MaxExternalEditors {
			break
		}
	}
	if len(out) == 0 {
		return BuiltinEditors()
	}
	return out
}

// ResolveDefaultEditor selects the default editor from configured editors
// (defaulting to VS Code / first configured editor).
func ResolveDefaultEditor(configured []ExternalEditor, defaultID string) ExternalEditor {
	list := EffectiveEditors(configured)
	if defaultID != "" {
		for _, ed := range list {
			if ed.ID == defaultID {
				return ed
			}
		}
	}
	for _, ed := range list {
		if ed.ID == "vscode" {
			return ed
		}
	}
	return list[0]
}

// EditorKind classifies an editor command into a known CLI argument convention.
func EditorKind(ed ExternalEditor) string {
	id := strings.ToLower(strings.TrimSpace(ed.ID))
	cmd := strings.ToLower(strings.TrimSpace(ed.Command))
	base := strings.ToLower(filepath.Base(strings.Trim(cmd, `"`)))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")

	switch {
	case id == "vscode" || base == "code" || base == "code-insiders":
		return "vscode"
	case id == "cursor" || base == "cursor":
		return "cursor"
	case id == "zed" || base == "zed" || base == "zeditor":
		return "zed"
	case base == "subl" || base == "sublime_text":
		return "sublime"
	case base == "nvim" || base == "vim" || base == "vi":
		return "vim"
	case base == "idea" || base == "goland" || base == "webstorm" || base == "pycharm" || base == "clion" || base == "rider" || base == "rustrover" || base == "phpstorm" || base == "rubymine" || base == "datagrip":
		return "jetbrains"
	default:
		return "custom"
	}
}

// DetectEditor resolves an editor's command to an executable path on the
// current platform (scanning PATH, common CLI directories, and macOS/Windows
// bundled app locations). Returns ("", false) if not found.
func DetectEditor(command string) (string, bool) {
	return detectEditorForOS(runtime.GOOS, command)
}

func detectEditorForOS(goos, command string) (string, bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	unquoted := stripMatchingQuotes(cmd)

	// Explicit path (absolute or containing separator).
	if filepath.IsAbs(unquoted) || strings.ContainsAny(unquoted, `/\`) {
		if info, err := os.Stat(unquoted); err == nil && !info.IsDir() {
			return unquoted, true
		}
		return "", false
	}

	// Compound command containing spaces: check the first token.
	if fields := strings.Fields(unquoted); len(fields) > 1 {
		if _, ok := detectEditorForOS(goos, fields[0]); ok {
			return cmd, true
		}
		return "", false
	}

	// 1. Check PATH.
	if p, err := exec.LookPath(unquoted); err == nil && p != "" {
		return p, true
	}

	// 2. Check fallback CLI directories and bundled editor CLI paths.
	for _, cand := range bundledEditorCandidates(goos, unquoted) {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, true
		}
	}

	return "", false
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

// FormatLocation formats path with optional 1-based line and column as
// path, path:line, or path:line:col.
func FormatLocation(target LaunchTarget) string {
	if target.IsDir || target.Line <= 0 {
		return target.Path
	}
	if target.Column > 0 {
		return fmt.Sprintf("%s:%d:%d", target.Path, target.Line, target.Column)
	}
	return fmt.Sprintf("%s:%d", target.Path, target.Line)
}

// BuildLaunchCommand constructs the executable and arguments to open target
// in ed (passing line and column numbers according to the editor's CLI rules).
func BuildLaunchCommand(goos string, ed ExternalEditor, resolvedExe string, target LaunchTarget) (exe string, args []string, err error) {
	if strings.TrimSpace(target.Path) == "" {
		return "", nil, errors.New("未指定要打开的路径")
	}
	cmdStr := strings.TrimSpace(ed.Command)
	if cmdStr == "" {
		return "", nil, errors.New("未配置编辑器命令")
	}

	// Custom placeholder template: e.g. `my-editor --file {file} --line {line}`
	if strings.Contains(cmdStr, "{file}") {
		lineStr := "1"
		if target.Line > 0 {
			lineStr = strconv.Itoa(target.Line)
		}
		colStr := "1"
		if target.Column > 0 {
			colStr = strconv.Itoa(target.Column)
		}
		parts := splitShellWords(cmdStr)
		if len(parts) == 0 {
			return "", nil, errors.New("无效的编辑器命令")
		}
		repl := strings.NewReplacer(
			"{file}", target.Path,
			"{line}", lineStr,
			"{col}", colStr,
		)
		exe = parts[0]
		if resolvedExe != "" && !strings.Contains(resolvedExe, " ") {
			exe = resolvedExe
		}
		for _, p := range parts[1:] {
			args = append(args, repl.Replace(p))
		}
		return exe, args, nil
	}

	// Compound command without placeholders (e.g. "open -a Sublime\\ Text").
	if !isDirectExecutable(cmdStr) && strings.ContainsAny(cmdStr, " \t") {
		parts := splitShellWords(cmdStr)
		if len(parts) == 0 {
			return "", nil, errors.New("无效的编辑器命令")
		}
		exe = parts[0]
		args = append(parts[1:], FormatLocation(target))
		return exe, args, nil
	}

	exe = resolvedExe
	if exe == "" {
		exe = stripMatchingQuotes(cmdStr)
	}

	kind := EditorKind(ed)
	loc := FormatLocation(target)
	switch kind {
	case "vscode":
		if !target.IsDir && target.Line > 0 {
			args = []string{"--goto", loc}
		} else {
			args = []string{target.Path}
		}
	case "cursor":
		if !target.IsDir && target.Line > 0 {
			args = []string{"--goto", loc}
		} else if target.IsDir {
			args = []string{"--new-window", target.Path}
		} else {
			args = []string{target.Path}
		}
	case "zed":
		args = []string{loc}
	case "sublime":
		args = []string{loc}
	case "vim":
		if !target.IsDir && target.Line > 0 {
			args = []string{"+" + strconv.Itoa(target.Line), target.Path}
		} else {
			args = []string{target.Path}
		}
	case "jetbrains":
		if !target.IsDir && target.Line > 0 {
			args = []string{"--line", strconv.Itoa(target.Line), target.Path}
		} else {
			args = []string{target.Path}
		}
	default:
		if !target.IsDir && target.Line > 0 {
			args = []string{loc}
		} else {
			args = []string{target.Path}
		}
	}

	// Windows .cmd/.bat shims must be invoked via cmd.exe /c with hidden window.
	if goos == "windows" {
		lowerExe := strings.ToLower(exe)
		if strings.HasSuffix(lowerExe, ".cmd") || strings.HasSuffix(lowerExe, ".bat") {
			cmdArgs := append([]string{"/d", "/c", exe}, args...)
			return "cmd.exe", cmdArgs, nil
		}
	}
	return exe, args, nil
}

// Launch starts ed detached to open target (with line/column if given).
func Launch(ed ExternalEditor, target LaunchTarget) error {
	resolved, found := DetectEditor(ed.Command)
	if !found {
		// On macOS, fall back to `/usr/bin/open -a <AppName> --args ...` when
		// the GUI bundle exists even if its CLI symlink is missing.
		if runtime.GOOS == "darwin" {
			if appPath := macOSAppBundle(ed); appPath != "" {
				return launchMacOSApp(appPath, ed, target)
			}
		}
		return fmt.Errorf("未找到编辑器「%s」（命令：%s），请检查是否已安装或在设置中修改路径", ed.Label, ed.Command)
	}

	exe, args, err := BuildLaunchCommand(runtime.GOOS, ed, resolved, target)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	if EditorKind(ed) != "vim" {
		hideConsoleWindow(cmd)
	}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动「%s」失败：%w", ed.Label, err)
	}
	_ = cmd.Process.Release()
	return nil
}

func macOSAppBundle(ed ExternalEditor) string {
	var names []string
	switch EditorKind(ed) {
	case "vscode":
		names = []string{"Visual Studio Code.app", "Visual Studio Code - Insiders.app"}
	case "cursor":
		names = []string{"Cursor.app"}
	case "zed":
		names = []string{"Zed.app", "Zed Preview.app", "Zed Nightly.app"}
	default:
		return ""
	}
	home, _ := os.UserHomeDir()
	dirs := []string{"/Applications"}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	for _, d := range dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if info, err := os.Stat(p); err == nil && info.IsDir() {
				return p
			}
		}
	}
	return ""
}

func launchMacOSApp(appPath string, ed ExternalEditor, target LaunchTarget) error {
	args := []string{"-a", appPath}
	if !target.IsDir && target.Line > 0 {
		loc := FormatLocation(target)
		switch EditorKind(ed) {
		case "vscode", "cursor":
			args = append(args, "--args", "--goto", loc)
		default:
			args = append(args, "--args", loc)
		}
	} else {
		args = append(args, target.Path)
	}
	cmd := exec.Command("/usr/bin/open", args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动「%s」失败：%w", ed.Label, err)
	}
	_ = cmd.Process.Release()
	return nil
}

func stripMatchingQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func isDirectExecutable(s string) bool {
	u := stripMatchingQuotes(s)
	if info, err := os.Stat(u); err == nil && !info.IsDir() {
		return true
	}
	return false
}

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			inWord = true
		case ' ', '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}
