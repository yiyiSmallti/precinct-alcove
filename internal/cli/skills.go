package cli

import (
	"context"
	"embed"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// The bundled skills. What is installed into an agent is SKILL.md, a short
// pointer; guide.md is printed by `alcove skills get`, so an agent always
// reads the guide of the Alcove it talks to, not of the day it was
// installed.
//
//go:embed skills
var skillFiles embed.FS

// SkillNames are the bundled skills.
var SkillNames = []string{"alcove-cli", "orchestration"}

// skillMark is on every SKILL.md Alcove installed.
const skillMark = "<!-- alcove-bundled-skill -->"

func skillFile(name, file string) string {
	b, _ := skillFiles.ReadFile("skills/" + name + "/" + file)
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func skillDescription(name string) string {
	for line := range strings.Lines(skillFile(name, "SKILL.md")) {
		if d, ok := strings.CutPrefix(line, "description:"); ok {
			return strings.TrimSpace(d)
		}
	}
	return ""
}

// SkillHost is where an agent, or several that share a folder, looks for
// the user's skills.
type SkillHost struct {
	ID    string
	Title string
	Dir   string
	// Uses are the commands that show the agent is here; none is always.
	Uses []string
}

// SkillHosts are the agents the bundled skills can go to.
func SkillHosts(home, data string) []SkillHost {
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	return []SkillHost{
		{"index", "内置执行者", filepath.Join(data, "personal", "skills"), nil},
		{"claude", "Claude Code", filepath.Join(claude, "skills"), []string{"claude"}},
		{"shared", "Codex、Gemini、Qwen、OpenCode、Copilot 等（~/.agents）", filepath.Join(home, ".agents", "skills"),
			[]string{"codex", "gemini", "qwen", "opencode", "copilot", "amp", "crush", "kimi", "goose", "droid"}},
		{"cursor", "Cursor Agent", filepath.Join(home, ".cursor", "skills"), []string{"cursor-agent"}},
		{"antigravity", "Antigravity CLI", filepath.Join(home, ".gemini", "config", "skills"), []string{"agy"}},
	}
}

func skillAgentNames() []string {
	return []string{"index", "claude", "shared", "cursor", "antigravity"}
}

// SkillState is one skill in one place.
type SkillState struct {
	Agent string `json:"agent"`
	Skill string `json:"skill"`
	// State is installed, not_installed, outdated (ours, of another
	// version) or different (the user's own of that name).
	State  string `json:"state"`
	Path   string `json:"path"`
	Backup string `json:"backup,omitempty"`
}

// CheckSkill looks at one skill of a host.
func CheckSkill(h SkillHost, name string) SkillState {
	st := SkillState{Agent: h.ID, Skill: name, State: NotInstalled, Path: filepath.Join(h.Dir, name, "SKILL.md")}
	b, err := os.ReadFile(st.Path)
	have := strings.ReplaceAll(string(b), "\r\n", "\n")
	switch {
	case err != nil:
		if _, err := os.Lstat(filepath.Join(h.Dir, name)); err == nil {
			st.State = "different"
		}
	case have == skillFile(name, "SKILL.md"):
		st.State = Installed
	case strings.Contains(have, skillMark):
		st.State = "outdated"
	default:
		st.State = "different"
	}
	return st
}

// InstallSkill puts the skill there. One of the user's own by that name is
// left alone unless replace, and then moved to backups first.
func InstallSkill(h SkillHost, name, backups string, replace bool) (SkillState, error) {
	st := CheckSkill(h, name)
	switch st.State {
	case Installed:
		return st, nil
	case "different":
		if !replace {
			return st, nil
		}
		dir := filepath.Join(h.Dir, name)
		st.Backup = filepath.Join(backups, "skills", h.ID+"-"+name+"-"+time.Now().Format("20060102-150405.000"))
		if err := os.MkdirAll(filepath.Dir(st.Backup), 0o700); err != nil {
			return st, err
		}
		if err := moveDir(dir, st.Backup); err != nil {
			return st, err
		}
	}
	if err := fsutil.WriteFile(st.Path, []byte(skillFile(name, "SKILL.md")), 0o644); err != nil {
		return st, err
	}
	st.State = Installed
	return st, nil
}

// moveDir renames from, or copies it where a rename cannot go (another
// disk) and removes it only once the copy is whole.
func moveDir(from, to string) error {
	if os.Rename(from, to) == nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(from); err != nil {
		return err
	} else if err := os.CopyFS(to, os.DirFS(real)); err != nil {
		return err
	}
	if fi, err := os.Lstat(from); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(from)
	}
	return os.RemoveAll(from)
}

func knownSkill(call Call) ([]string, error) {
	if len(call.Args) == 0 {
		return SkillNames, nil
	}
	if !slices.Contains(SkillNames, call.Args[0]) {
		return nil, usageError("没有技能「%s」，有：%s", call.Args[0], strings.Join(SkillNames, "、"))
	}
	return call.Args, nil
}

func localSkillsList(context.Context, *Env, Call) (any, error) {
	var out []map[string]string
	for _, name := range SkillNames {
		out = append(out, map[string]string{"name": name, "description": skillDescription(name)})
	}
	return map[string]any{"skills": out}, nil
}

func localSkillsGet(_ context.Context, _ *Env, call Call) (any, error) {
	names, err := knownSkill(call)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": names[0], "text": skillFile(names[0], "guide.md")}, nil
}

func localSkillsInstall(_ context.Context, e *Env, call Call) (any, error) {
	names, err := knownSkill(call)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	hosts := SkillHosts(home, e.Data)
	if want := call.Flags["agent"]; want != "" {
		ids := strings.Split(want, ",")
		for i, id := range ids {
			// An agent by its command is where that agent looks.
			ids[i] = strings.TrimSpace(id)
			at := slices.IndexFunc(hosts, func(h SkillHost) bool { return h.ID == ids[i] || slices.Contains(h.Uses, ids[i]) })
			if at < 0 {
				return nil, usageError("不知道「%s」的技能放在哪里，可选：%s", id, strings.Join(skillAgentNames(), "、"))
			}
			ids[i] = hosts[at].ID
		}
		hosts = slices.DeleteFunc(hosts, func(h SkillHost) bool { return !slices.Contains(ids, h.ID) })
	} else {
		hosts = slices.DeleteFunc(hosts, func(h SkillHost) bool { return !h.Here(e.Getenv("PATH")) })
	}
	out := []SkillState{}
	var kept []string
	for _, h := range hosts {
		for _, name := range names {
			st, err := InstallSkill(h, name, filepath.Join(e.Data, "backups"), call.Flags["yes"] == "true")
			if err != nil {
				return nil, err
			}
			if st.State == "different" {
				kept = append(kept, st.Path)
			}
			out = append(out, st)
		}
	}
	if len(kept) > 0 {
		return nil, &Error{Code: "conflict", Message: "这些位置已有你自己的同名技能，没有改动：" + strings.Join(kept, "、"), Next: "要替换就加 --yes，原来的会先备份。其余位置已装好。"}
	}
	return map[string]any{"installed": out}, nil
}

// Here reports whether one of the host's agents is on path, or it needs
// none.
func (h SkillHost) Here(path string) bool {
	if len(h.Uses) == 0 {
		return true
	}
	for _, dir := range filepath.SplitList(path) {
		for _, name := range h.Uses {
			for _, ext := range []string{"", ".exe", ".cmd"} {
				if fi, err := os.Stat(filepath.Join(dir, name+ext)); err == nil && !fi.IsDir() {
					return true
				}
			}
		}
	}
	return false
}
