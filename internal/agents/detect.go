package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Status is what the page knows of one agent on this computer.
type Status struct {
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
		if s.Installed() {
			out = append(out, s)
		}
	}
	return out
}

// Detect looks every agent of the catalog up as the user's login shell
// does, asks each one found for its version and the package managers which
// of them they installed. It takes a few seconds (one login shell, the
// version calls side by side); callers run it off the UI thread.
func Detect(ctx context.Context) Report {
	path := LoginPATH(ctx)
	r := Report{PATH: path, At: time.Now()}
	r.Agents = make([]Status, len(Catalog))
	managers := map[string]bool{}
	for _, m := range []string{NPM, UV, Brew, "curl"} {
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
		st := Status{Agent: a, HasManager: managers[a.Needs()]}
		st.Path = LookPath(a.ID, path)
		r.Agents[i] = st
		if st.Path == "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v := version(ctx, r.Agents[i].Path, path)
			mu.Lock()
			r.Agents[i].Version = v
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	for i := range r.Agents {
		a := &r.Agents[i]
		a.Managed = a.Installed() && listed[a.Manager][a.Package]
	}
	return r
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
	// env, not echo $PATH: every shell exports PATH joined with colons,
	// while fish's own $PATH is a list.
	out, err := exec.CommandContext(ctx, termsess.LoginShell(), "-l", "-c", "env").Output()
	if err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(out)))
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		path := ""
		for sc.Scan() {
			if p, ok := strings.CutPrefix(sc.Text(), "PATH="); ok {
				path = p // the last one: profiles may print before env
			}
		}
		if path != "" {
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
		if dir == "" {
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

// version runs `<cmd> --version` and takes the version from its first
// lines.
func version(ctx context.Context, cmd, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := command(ctx, cmd, "--version")
	c.Env = commandEnv(path)
	c.Stdin = nil
	out, _ := c.CombinedOutput()
	for _, l := range strings.Split(string(out), "\n") {
		if v := versionRE.FindString(l); v != "" {
			return v
		}
	}
	return ""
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
