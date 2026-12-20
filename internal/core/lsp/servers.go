package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// Server is a kind of language server: the files it reads, and the programs
// that may serve them, the preferred first.
type Server struct {
	Name      string // of the first program, as it is shown
	languages map[string]string
	programs  []program
	// markers are the files of a project's top folder, for servers that do
	// not look for projects below the folder they are given.
	markers []string
	// manifests are files that are no source but change what the server
	// knows, watched with the sources.
	manifests []string
	options   any
	install   func(goos string) string
}

type program struct {
	name string
	args []string
}

// Install is the command that installs the server on this computer. It is
// only ever shown: Alcove does not run it.
func (s *Server) Install() string { return s.install(runtime.GOOS) }

// Handles reports whether file is one the server reads.
func (s *Server) Handles(file string) bool { return s.languageID(file) != "" }

func (s *Server) languageID(file string) string {
	return s.languages[strings.ToLower(filepath.Ext(file))]
}

func always(cmd string) func(string) string { return func(string) string { return cmd } }

func perSystem(mac, windows, linux string) func(string) string {
	return func(goos string) string {
		switch goos {
		case "darwin":
			return mac
		case "windows":
			return windows
		}
		return linux
	}
}

var servers = []*Server{
	{
		Name:      "gopls",
		languages: map[string]string{".go": "go"},
		programs:  []program{{"gopls", nil}},
		manifests: []string{"go.mod", "go.sum", "go.work"},
		install:   always("go install golang.org/x/tools/gopls@latest"),
	},
	{
		Name: "typescript-language-server",
		languages: map[string]string{
			".ts": "typescript", ".mts": "typescript", ".cts": "typescript", ".tsx": "typescriptreact",
			".js": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".jsx": "javascriptreact",
		},
		programs:  []program{{"typescript-language-server", []string{"--stdio"}}, {"vtsls", []string{"--stdio"}}},
		manifests: []string{"tsconfig.json", "jsconfig.json", "package.json"},
		// Without it the server downloads the types of a JavaScript
		// project's packages on its own.
		options: map[string]any{"hostInfo": "Alcove", "disableAutomaticTypingAcquisition": true},
		install: always("npm install -g typescript-language-server typescript"),
	},
	{
		Name:      "pyright",
		languages: map[string]string{".py": "python", ".pyi": "python"},
		programs: []program{
			{"basedpyright-langserver", []string{"--stdio"}},
			{"pyright-langserver", []string{"--stdio"}},
			{"pylsp", nil},
		},
		manifests: []string{"pyproject.toml", "pyrightconfig.json"},
		install:   always("npm install -g pyright"),
	},
	{
		Name:      "rust-analyzer",
		languages: map[string]string{".rs": "rust"},
		programs:  []program{{"rust-analyzer", nil}},
		markers:   []string{"Cargo.toml"},
		manifests: []string{"Cargo.toml", "Cargo.lock"},
		// Its own checks build the whole project, in the folder the
		// project's builds lock.
		options: map[string]any{"checkOnSave": false, "cargo": map[string]any{"targetDir": true}},
		install: always("rustup component add rust-analyzer"),
	},
	{
		Name: "clangd",
		languages: map[string]string{
			".c": "c", ".h": "cpp", ".cpp": "cpp", ".cc": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp", ".hxx": "cpp",
			".m": "objective-c", ".mm": "objective-cpp",
		},
		programs:  []program{{"clangd", nil}},
		manifests: []string{"compile_commands.json", "compile_flags.txt"},
		install:   perSystem("xcode-select --install", "winget install LLVM.LLVM", "sudo apt install clangd"),
	},
	{
		Name:      "jdtls",
		languages: map[string]string{".java": "java"},
		programs:  []program{{"jdtls", nil}},
		markers:   []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"},
		manifests: []string{"pom.xml", "build.gradle", "build.gradle.kts"},
		install:   perSystem("brew install jdtls", "scoop install jdtls", "brew install jdtls"),
	},
	{
		Name:      "sourcekit-lsp",
		languages: map[string]string{".swift": "swift"},
		programs:  []program{{"sourcekit-lsp", nil}},
		markers:   []string{"Package.swift"},
		manifests: []string{"Package.swift"},
		install:   perSystem("xcode-select --install", "winget install Swift.Toolchain", "swiftly install latest"),
	},
	{
		Name:      "intelephense",
		languages: map[string]string{".php": "php"},
		programs:  []program{{"intelephense", []string{"--stdio"}}},
		manifests: []string{"composer.json"},
		install:   always("npm install -g intelephense"),
	},
	{
		Name:      "ruby-lsp",
		languages: map[string]string{".rb": "ruby"},
		programs:  []program{{"ruby-lsp", nil}},
		manifests: []string{"Gemfile", "Gemfile.lock"},
		install:   always("gem install ruby-lsp"),
	},
	{
		Name:      "bash-language-server",
		languages: map[string]string{".sh": "shellscript", ".bash": "shellscript"},
		programs:  []program{{"bash-language-server", []string{"start"}}},
		install:   always("npm install -g bash-language-server"),
	},
}

// Target is the server for a file of a project on this computer.
type Target struct {
	Server *Server
	Name   string // of the program found, else of the server
	Bin    string // "" when none is installed
	Args   []string
	Root   string // the project's folder the server is given
}

// Find is the server for file in the workspace at root; its Server is nil
// for a kind of file none is known for. Nothing is run but the Mac's own
// xcode-select.
func Find(root, file string) Target {
	for _, s := range servers {
		if !s.Handles(file) {
			continue
		}
		t := Target{Server: s, Name: s.Name, Root: projectRoot(root, file, s.markers)}
		for _, p := range s.programs {
			if bin := lookUp(root, file, p.name); bin != "" {
				t.Name, t.Bin, t.Args = p.name, bin, p.args
				break
			}
		}
		return t
	}
	return Target{}
}

func lookUp(root, file, name string) string {
	bin, err := editorx.FindTool(root, file, name)
	if err != nil {
		for _, dir := range toolDirs() {
			if bin, err = exec.LookPath(filepath.Join(dir, name)); err == nil {
				break
			}
		}
	}
	if err != nil || !filepath.IsAbs(bin) {
		return ""
	}
	// Without the developer tools, the Mac's own programs only offer to
	// install them.
	if runtime.GOOS == "darwin" && filepath.Dir(bin) == "/usr/bin" && exec.Command("/usr/bin/xcode-select", "-p").Run() != nil {
		return ""
	}
	return bin
}

// toolDirs are where go and cargo install programs, which are often not on
// PATH.
func toolDirs() []string {
	var dirs []string
	if d := os.Getenv("GOBIN"); d != "" {
		dirs = append(dirs, d)
	}
	for _, d := range filepath.SplitList(os.Getenv("GOPATH")) {
		dirs = append(dirs, filepath.Join(d, "bin"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "go", "bin"), filepath.Join(home, ".cargo", "bin"))
	}
	return dirs
}

// projectRoot is the topmost folder from root down to file's that has one of
// markers, root when none has.
func projectRoot(root, file string, markers []string) string {
	root = filepath.Clean(root)
	best := root
	if len(markers) == 0 || !editorx.Within(root, filepath.Dir(file)) {
		return best
	}
	for dir := filepath.Dir(filepath.Clean(file)); ; dir = filepath.Dir(dir) {
		for _, m := range markers {
			if st, err := os.Stat(filepath.Join(dir, m)); err == nil && st.Mode().IsRegular() {
				best = dir
				break
			}
		}
		if dir == root || dir == filepath.Dir(dir) {
			return best
		}
	}
}
