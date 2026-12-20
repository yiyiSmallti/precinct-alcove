package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Status is what the page knows of one agent on this computer.
type Status struct {
	Pref Preferences
	Agent
	// Path is the command the login shell finds, "" for none.
	Path string
	// Version is what `<command> --version` printed, as a version when it
	// holds one; "" when it printed nothing in time.
	Version string
	// Managed is set when Manager lists the agent's package: Alcove can
	// update and uninstall it.
	Managed bool
	// HasManager is set when Manager itself is on the PATH, so that the
	// agent can be installed.
	HasManager bool
	// Latest is the newest version its package manager offers, "" when
	// unknown (an install script's agent, or the registry did not answer).
	Latest string
}

// Outdated reports whether Latest is newer than the installed Version.
func (s Status) Outdated() bool {
	return s.Version != "" && s.Latest != "" && CompareVersions(s.Latest, s.Version) > 0
}

// Installed reports whether the login shell finds the agent.
func (s Status) Installed() bool { return s.Path != "" }

// Report is one detection of all the catalog's agents.
type Report struct {
	Agents []Status
	// PATH is the login shell's, which the detection and installs used.
	PATH string
	At   time.Time
}

// Find is s's agent of id.
func (r Report) Find(id string) (Status, bool) {
	for _, s := range r.Agents {
		if s.ID == id {
			return s, true
		}
	}
	return Status{}, false
}

// Installed are the agents the login shell finds, in catalog order.
func (r Report) Installed() []Status {
	var out []Status
	for _, s := range r.Agents {
		if s.Installed() && !s.Pref.Disabled {
			out = append(out, s)
		}
	}
	return out
}

// InstalledAgents returns the catalog definitions of the installed agents.
func (r Report) InstalledAgents() []Agent {
	var out []Agent
	for _, s := range r.Agents {
		if s.Installed() && !s.Pref.Disabled {
			out = append(out, s.Agent)
		}
	}
	return out
}

// DetectInstalled returns the catalog agents found on the user's login shell
// PATH, without running version or package-manager registry checks.
func DetectInstalled(ctx context.Context) []Agent { return ConfiguredInstalled(ctx, nil) }
func ConfiguredInstalled(ctx context.Context, prefs map[string]Preferences) []Agent {
	path := LoginPATH(ctx)
	var out []Agent
	for _, a := range Catalog {
		if p := prefs[a.ID]; !p.Disabled && a.Resolve(path, p.Path) != "" {
			out = append(out, a)
		}
	}
	return out
}

// Detect looks every agent of the catalog up as the user's login shell
// does, asks each one found for its version and the package managers which
// of them they installed. It takes a few seconds (one login shell, the
// version calls side by side); callers run it off the UI thread.
func Detect(ctx context.Context) Report { return DetectWith(ctx, nil) }
func DetectWith(ctx context.Context, prefs map[string]Preferences) Report {
	path := LoginPATH(ctx)
	r := Report{PATH: path, At: time.Now()}
	r.Agents = make([]Status, len(Catalog))
	managers := map[string]bool{}
	for _, m := range []string{NPM, UV, Brew, "curl", "powershell.exe"} {
		managers[m] = LookPath(m, path) != ""
	}
	var wg sync.WaitGroup
	listed := map[string]map[string]bool{}
	var mu sync.Mutex
	for _, m := range []string{NPM, UV, Brew} {
		if !managers[m] {
			continue
		}
		wg.Add(1)
		go func(m string) {
			defer wg.Done()
			l := listPackages(ctx, m, path)
			mu.Lock()
			listed[m] = l
			mu.Unlock()
		}(m)
	}
	for i, a := range Catalog {
		st := Status{Agent: a, Pref: prefs[a.ID], HasManager: managers[a.Needs()]}
		st.Path = a.Resolve(path, st.Pref.Path)
		r.Agents[i] = st
		if st.Path == "" || st.Pref.Disabled {
			continue
		}
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			v := version(ctx, r.Agents[i].Path, commandEnv(path))
			mu.Lock()
			r.Agents[i].Version = v
			mu.Unlock()
		}(i)
		go func(i int) {
			defer wg.Done()
			if !managers[a.Manager] {
				return
			}
			v := latest(ctx, a, path)
			mu.Lock()
			r.Agents[i].Latest = v
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	for i := range r.Agents {
		a := &r.Agents[i]
		a.Managed = a.Pref.Path == "" && a.Installed() && listed[a.Manager][a.Package]
	}
	return r
}

// RestoreDesktopPATH runs once before the macOS window or headless host
// launches plugins. Even an absolute npm CLI may need /usr/bin/env node.
func RestoreDesktopPATH() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return os.Setenv("PATH", LoginPATH(ctx))
}

// LoginPATH is the PATH of the user's login shell, the one terminal
// sessions run their programs with; Alcove's own when the shell does not
// answer in time.
func LoginPATH(ctx context.Context) string {
	if runtime.GOOS == "windows" {
		return os.Getenv("PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Finder does not source .zshrc. Ask an interactive login shell for
	// PATH alone, including version managers, without importing its secrets.
	args := []string{"-l"}
	sh := termsess.LoginShell()
	switch filepath.Base(sh) {
	case "zsh", "bash", "fish":
		args = append(args, "-i")
	}
	// Use the exported value (fish's $PATH is a list). Profiles can write
	// banners, so only accept output between our markers.
	const marker = "__ALCOVE_PATH__"
	const probe = "printf '" + marker + "'; /usr/bin/printenv PATH; printf '" + marker + "'"
	cmd := exec.CommandContext(ctx, sh, append(args, "-c", probe)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err == nil {
		_, rest, found := strings.Cut(string(out), marker)
		path, _, complete := strings.Cut(rest, marker)
		if path = strings.TrimRight(path, "\r\n"); found && complete && path != "" {
			return path
		}
	}
	return os.Getenv("PATH")
}

// LookPath finds the command name on path, as the shell would: the first
// executable file of that name; "" when there is none.
func LookPath(name, path string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = nil
		if filepath.Ext(name) != "" {
			exts = []string{""}
		}
		for _, e := range strings.Split(os.Getenv("PATHEXT"), ";") {
			if e != "" {
				exts = append(exts, strings.ToLower(e))
			}
		}
		if len(exts) == 0 {
			exts = []string{".com", ".exe", ".bat", ".cmd"}
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, e := range exts {
			p := filepath.Join(dir, name+e)
			fi, err := os.Stat(p)
			if err != nil || fi.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && fi.Mode()&0o111 == 0 {
				continue
			}
			return p
		}
	}
	return ""
}

// commandEnv is the environment of the commands the page runs: Alcove's
// own, with the login shell's PATH and without Alcove's variables and API
// keys, as a terminal session has it.
func commandEnv(path string) []string {
	drop := map[string]bool{"PATH": true}
	for _, k := range termsess.Dropped(os.Environ()) {
		drop[k] = true
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			env = append(env, kv)
		}
	}
	return append(env, "PATH="+path)
}

var versionRE = regexp.MustCompile(`\d+\.\d+(\.\d+)?([-+.][0-9A-Za-z.-]+)?`)

// version runs `<cmd> --version` (or args) with env and takes the version
// from its first lines.
func version(ctx context.Context, cmd string, env []string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if len(args) == 0 {
		args = []string{"--version"}
	}
	c := command(ctx, cmd, args...)
	c.Env = env
	c.Stdin = nil
	out, _ := c.CombinedOutput()
	for _, l := range strings.Split(string(out), "\n") {
		if v := versionRE.FindString(l); v != "" {
			return v
		}
	}
	return ""
}

// latest asks a's package manager for the newest version of its package:
// npm's registry (the user's, as npm is configured), brew's formula, PyPI
// for uv's tools. "" when it does not answer in time.
func latest(ctx context.Context, a Agent, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch a.Manager {
	case NPM:
		c := command(ctx, LookPath(NPM, path), "view", a.Package, "version")
		c.Env = commandEnv(path)
		out, err := c.Output()
		if err != nil {
			return ""
		}
		return versionRE.FindString(string(out))
	case Brew:
		c := command(ctx, LookPath(Brew, path), "info", "--json=v2", a.Package)
		c.Env = append(commandEnv(path), "HOMEBREW_NO_AUTO_UPDATE=1")
		out, err := c.Output()
		if err != nil {
			return ""
		}
		var v struct {
			Formulae []struct {
				Versions struct {
					Stable string `json:"stable"`
				} `json:"versions"`
			} `json:"formulae"`
		}
		if json.Unmarshal(out, &v) != nil || len(v.Formulae) == 0 {
			return ""
		}
		return v.Formulae[0].Versions.Stable
	case UV:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://pypi.org/pypi/"+url.PathEscape(a.Package)+"/json", nil)
		if err != nil {
			return ""
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		var v struct {
			Info struct {
				Version string `json:"version"`
			} `json:"info"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&v) != nil {
			return ""
		}
		return v.Info.Version
	}
	return ""
}

// CompareVersions orders two versions by their dotted numbers: -1, 0 or 1.
// A version with a pre-release suffix comes before the same one without.
func CompareVersions(a, b string) int {
	na, pa := splitVersion(a)
	nb, pb := splitVersion(b)
	for i := 0; i < len(na) || i < len(nb); i++ {
		var x, y int
		if i < len(na) {
			x = na[i]
		}
		if i < len(nb) {
			y = nb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case pa == pb:
		return 0
	case pa == "":
		return 1
	case pb == "":
		return -1
	case pa < pb:
		return -1
	}
	return 1
}

func splitVersion(v string) (nums []int, pre string) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v, pre = v[:i], v[i+1:]
	}
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		nums = append(nums, n)
	}
	return nums, pre
}

// command runs name with args. On Windows a .cmd or .bat (npm's, and the
// shims npm makes for agents) goes through cmd.exe: CreateProcess does not
// run batch files. The args here are fixed flags, nothing cmd.exe would
// read as its own.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".cmd", ".bat":
			return exec.CommandContext(ctx, "cmd.exe", append([]string{"/d", "/c", name}, args...)...)
		}
	}
	return exec.CommandContext(ctx, name, args...)
}

// listPackages is what manager m says it installed: npm's global packages,
// uv's tools, brew's formulae.
func listPackages(ctx context.Context, m, path string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var c *exec.Cmd
	switch m {
	case NPM:
		c = command(ctx, LookPath(NPM, path), "ls", "-g", "--depth=0", "--json")
	case UV:
		c = command(ctx, LookPath(UV, path), "tool", "list")
	case Brew:
		c = command(ctx, LookPath(Brew, path), "list", "--formula", "-1")
	default:
		return nil
	}
	c.Env = commandEnv(path)
	out, _ := c.Output() // npm ls exits 1 on a peer problem and still lists
	return parsePackages(m, out)
}

func parsePackages(m string, out []byte) map[string]bool {
	got := map[string]bool{}
	switch m {
	case NPM:
		var v struct {
			Dependencies map[string]json.RawMessage `json:"dependencies"`
		}
		if json.Unmarshal(out, &v) == nil {
			for k := range v.Dependencies {
				got[k] = true
			}
		}
	case UV:
		// "kimi-cli v0.40.0" on a line, its commands "- kimi" under it.
		for _, l := range strings.Split(string(out), "\n") {
			if l == "" || strings.HasPrefix(l, "-") || strings.HasPrefix(l, " ") {
				continue
			}
			got[strings.Fields(l)[0]] = true
		}
	case Brew:
		for _, l := range strings.Split(string(out), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				got[l] = true
			}
		}
	}
	return got
}

// Run runs a shell command of the page (an install or uninstall) in the
// user's login shell, sending its output line by line to out. It returns
// the command's error; the caller detects again after it.
func Run(ctx context.Context, command string, out func(string)) error {
	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		c = exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-Command", command)
	} else {
		c = exec.CommandContext(ctx, termsess.LoginShell(), "-l", "-c", command)
	}
	env := commandEnv(LoginPATH(ctx))
	// No prompts: an install that would wait on a question fails instead.
	c.Env = append(env, "CI=1", "npm_config_yes=true", "HOMEBREW_NO_AUTO_UPDATE=1", "NONINTERACTIVE=1")
	c.Stdin = nil
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		pw.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			if out != nil {
				out(sc.Text())
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := c.Wait()
	pw.Close()
	<-done
	return err
}
