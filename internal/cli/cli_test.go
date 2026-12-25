package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type output struct{ out, err bytes.Buffer }

func testEnv(t *testing.T) (*Env, *output) {
	t.Helper()
	o := &output{}
	return &Env{Stdin: strings.NewReader("来自标准输入"), Stdout: &o.out, Stderr: &o.err, Getenv: func(string) string { return "" },
		Cwd: t.TempDir(), Data: t.TempDir(), Exe: "/opt/Al'cove/alcove", Version: "1.2.3"}, o
}

func TestBuiltinExecutorSkillHostKeepsID(t *testing.T) {
	hosts := SkillHosts(t.TempDir(), t.TempDir())
	if len(hosts) == 0 || hosts[0].ID != "index" || hosts[0].Title != "内置执行者" {
		t.Fatalf("built-in executor skill host = %+v", hosts)
	}
}

func TestWanted(t *testing.T) {
	for args, want := range map[string]bool{"": false, "task list": true, "status": true, "--help": true, "alcove://join?x=1": false, "--host": false, "--queue": false, "--psn_0_1": false} {
		if got := Wanted(append([]string{"alcove"}, strings.Fields(args)...)); got != want {
			t.Errorf("%q: %v", args, got)
		}
	}
}

// Wrong command lines end at once, with exit code 2, without Alcove.
func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"task", "fly"}, {"task", "read"}, {"task", "list", "--nope"}, {"task", "list", "extra"},
		{"file", "open"}, {"task", "read", "--task"}, {"skills", "get", "nothing"},
	} {
		e, o := testEnv(t)
		if code := Main(context.Background(), e, append(args, "--json")); code != 2 {
			t.Errorf("%v: exit %d %s", args, code, o.out.String())
		}
		var got struct {
			OK    bool
			Error Error
		}
		if err := json.Unmarshal(o.out.Bytes(), &got); err != nil || got.OK || got.Error.Code != CodeUsage {
			t.Errorf("%v: %s", args, o.out.String())
		}
	}
}

func TestNotRunning(t *testing.T) {
	e, o := testEnv(t)
	if code := Main(context.Background(), e, []string{"task", "list"}); code != 1 || !strings.Contains(o.err.String(), CodeUnavailable) || o.out.Len() != 0 {
		t.Fatalf("%d %s", code, o.err.String())
	}
	// Asking whether it runs is not an error.
	e, o = testEnv(t)
	if code := Main(context.Background(), e, []string{"status", "--json"}); code != 0 || !strings.Contains(o.out.String(), `"running": false`) {
		t.Fatalf("%d %s", code, o.out.String())
	}
}

// Agents and tools read the commands from here: every one is described, its
// path is its own, and help knows it.
func TestAgentContext(t *testing.T) {
	e, o := testEnv(t)
	if code := Main(context.Background(), e, []string{"agent-context", "--json"}); code != 0 {
		t.Fatal(o.err.String())
	}
	var got struct {
		Result struct {
			SchemaVersion, CommandCount int
			Commands                    []contextCommand
		}
	}
	if err := json.Unmarshal(o.out.Bytes(), &got); err != nil || got.Result.SchemaVersion != 1 || got.Result.CommandCount != len(Commands) || len(got.Result.Commands) != len(Commands) {
		t.Fatal(err, got.Result.CommandCount)
	}
	seen := map[string]bool{}
	for _, c := range Commands {
		for _, p := range append([][]string{c.Path}, c.Aliases...) {
			path := strings.Join(p, " ")
			if seen[path] {
				t.Errorf("two commands are %q", path)
			}
			seen[path] = true
			e, o := testEnv(t)
			if code := Main(context.Background(), e, append(append([]string{}, p...), "--help")); code != 0 || !strings.Contains(o.out.String(), c.Summary) {
				t.Errorf("%s --help: %d %s", path, code, o.err.String())
			}
		}
		if c.Destructive {
			if f, _ := c.flag("yes"); f == nil {
				t.Errorf("%v loses things and takes no --yes", c.Path)
			}
		}
	}
}

func TestInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("edits the registry")
	}
	home := t.TempDir()
	in := &Installer{Exe: "/opt/Al'cove/alcove", Home: home, PATH: "/usr/bin", Shell: "/bin/zsh", Backups: filepath.Join(home, "backups")}
	profile := filepath.Join(home, ".zprofile")
	if err := os.WriteFile(profile, []byte("export MINE=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := in.Status()
	if err != nil || st.State != NotInstalled || st.Edits != profile {
		t.Fatalf("%+v %v", st, err)
	}
	for range 2 { // again changes nothing more
		if st, err = in.Install(); err != nil || st.State != Installed || !st.OnPath {
			t.Fatalf("%+v %v", st, err)
		}
	}
	b, _ := os.ReadFile(profile)
	if text := string(b); !strings.HasPrefix(text, "export MINE=1\n") || strings.Count(text, ".local/bin") != 1 {
		t.Fatalf("profile: %s", text)
	}
	if fi, _ := os.Stat(profile); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	kept, _ := filepath.Glob(filepath.Join(in.Backups, ".zprofile.*"))
	if len(kept) != 1 {
		t.Fatal("no backup of the profile")
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != "export MINE=1" {
		t.Fatalf("backup: %s", b)
	}
	in.Exe = "/elsewhere/alcove"
	if st, _ = in.Status(); st.State != Stale {
		t.Fatalf("%+v", st)
	}
	if st, err = in.Uninstall(); err != nil || st.State != NotInstalled {
		t.Fatalf("%+v %v", st, err)
	}
	// Another program's alcove is neither replaced nor removed.
	if err := os.WriteFile(st.Path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Install(); err == nil {
		t.Fatal("replaced another program")
	}
	if _, err := in.Uninstall(); err == nil {
		t.Fatal("removed another program")
	}
	if b, _ := os.ReadFile(st.Path); string(b) != "#!/bin/sh\n" {
		t.Fatalf("%s", b)
	}
}

// The command Alcove keeps for its agents runs its executable, whatever is
// in the paths, on the data directory it is for.
func TestShim(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a batch file there")
	}
	dir := filepath.Join(t.TempDir(), "it's $HOME")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	got := string(shim(filepath.Join(dir, "alcove"), dir))
	q := strings.ReplaceAll(dir, "'", `'\''`)
	if !strings.Contains(got, "ALCOVE_DATA_DIR='"+q+"'\n") || !strings.Contains(got, "exec '"+q+"/alcove' \"$@\"") {
		t.Fatal(got)
	}
}

func TestInstallSkill(t *testing.T) {
	root := t.TempDir()
	h := SkillHost{ID: "codex", Dir: filepath.Join(root, "skills")}
	backups := filepath.Join(root, "backups")
	for _, name := range SkillNames {
		st, err := InstallSkill(h, name, backups, false)
		if err != nil || st.State != Installed || CheckSkill(h, name).State != Installed {
			t.Fatalf("%+v %v", st, err)
		}
		b, _ := os.ReadFile(st.Path)
		if text := string(b); !strings.HasPrefix(text, "---\nname: "+name+"\n") || !strings.Contains(text, "skills get "+name) || len(skillDescription(name)) == 0 {
			t.Fatalf("%s: %s", name, text)
		}
		if len(skillFile(name, "guide.md")) < 500 {
			t.Fatalf("%s has no guide", name)
		}
	}
	// An older one of Alcove's is brought up to date without asking.
	path := filepath.Join(h.Dir, "orchestration", "SKILL.md")
	if err := os.WriteFile(path, []byte("old "+skillMark), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := CheckSkill(h, "orchestration"); st.State != "outdated" {
		t.Fatalf("%+v", st)
	}
	if st, err := InstallSkill(h, "orchestration", backups, false); err != nil || st.State != Installed || st.Backup != "" {
		t.Fatalf("%+v %v", st, err)
	}
	// The user's own stays until they say so, and is kept then.
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := InstallSkill(h, "orchestration", backups, false); err != nil || st.State != "different" {
		t.Fatalf("%+v %v", st, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Fatalf("%s", b)
	}
	st, err := InstallSkill(h, "orchestration", backups, true)
	if err != nil || st.State != Installed {
		t.Fatalf("%+v %v", st, err)
	}
	if b, _ := os.ReadFile(filepath.Join(st.Backup, "SKILL.md")); string(b) != "mine" {
		t.Fatalf("backup: %s", b)
	}
}

// Every command the guides teach exists, with the flags they use.
func TestGuidesMatchCommands(t *testing.T) {
	for _, name := range SkillNames {
		text := strings.ReplaceAll(skillFile(name, "guide.md")+"\n"+skillFile(name, "SKILL.md"), "ALCOVE ", "alcove ")
		taught := 0
		for _, part := range strings.Split(text, "alcove ")[1:] {
			line, _, _ := strings.Cut(part, "\n")
			rest, _, _ := strings.Cut(line, "`")
			if rest == "" || rest[0] > 'z' { // the name in a sentence
				continue
			}
			taught++
			words := strings.Fields(rest)
			c, _ := find(words)
			if c == nil {
				if !strings.Contains(rest, "<") && !strings.HasPrefix(rest, "--") {
					t.Errorf("%s teaches %q", name, line)
				}
				continue
			}
			for _, w := range words {
				flag, isFlag := strings.CutPrefix(w, "--")
				if !isFlag || flag == "json" || flag == "help" || flag == "" {
					continue
				}
				if f, _ := c.flag(flag); f == nil {
					t.Errorf("%s teaches --%s of %v", name, flag, c.Path)
				}
			}
		}
		if taught < 5 {
			t.Errorf("%s: only %d commands read", name, taught)
		}
	}
}
