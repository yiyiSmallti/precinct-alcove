package bots

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type DirectoryBot struct {
	Name, Soul string
	Notes      []string
	Skills     map[string]string
	Imported   bool
	// Schedule is the routine the owner chose to start the bot with.
	Schedule []Trigger
}

var identityLine = regexp.MustCompile("(?im)^[-* #]*name[* ]*[:：][* ]*([^\r\n]+)")
var credentialLine = regexp.MustCompile("(?i)([:=]\\s*[\"']?(sk-|ghp_|github_pat_|xox[baprs]-)|(?:api[_ -]?key|token|pass(?:word|wd)|secret|cookie|authorization|私钥|密钥|密码)[\"' ]*[:=：]\\s*\\S|-----BEGIN .*PRIVATE KEY|\\b(?:sk-|ghp_|github_pat_|xox[baprs]-)[A-Za-z0-9_-]{12,})")
var skillFolder = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)

// Read only known Markdown files. No config, credentials, executables or links.
func ReadDirectory(dir string) (DirectoryBot, error) {
	draft := DirectoryBot{Imported: true, Skills: map[string]string{}}
	if !filepath.IsAbs(dir) {
		return draft, errors.New("请选择工作目录的绝对路径")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return draft, err
	}
	defer root.Close()
	if fi, e := root.Lstat("workspace"); e == nil && fi.IsDir() && filepath.Base(dir) != "workspace" {
		if _, e = root.Lstat("SOUL.md"); os.IsNotExist(e) {
			return ReadDirectory(filepath.Join(dir, "workspace"))
		}
	}
	if fi, e := root.Lstat("memories"); e == nil && !fi.IsDir() {
		return draft, errors.New("记忆目录不能是链接")
	}
	budget := 128 << 10
	read := func(rel string) (string, error) {
		fi, e := root.Lstat(rel)
		if os.IsNotExist(e) {
			return "", nil
		}
		if e != nil {
			return "", e
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("%s 不是普通文件", rel)
		}
		f, e := root.Open(rel)
		if e != nil {
			return "", e
		}
		defer f.Close()
		raw, e := io.ReadAll(io.LimitReader(f, int64(budget)+1))
		if e != nil {
			return "", e
		}
		budget -= len(raw)
		if budget < 0 || !utf8.Valid(raw) || credentialLine.Match(raw) || strings.ContainsRune(string(raw), 0) {
			return "", fmt.Errorf("%s 太大、不是文本或含疑似凭据，已停止导入", rel)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	for _, name := range []string{"IDENTITY.md", "SOUL.md", "AGENTS.md", "USER.md", "MEMORY.md", "memories/USER.md", "memories/MEMORY.md"} {
		body, e := read(name)
		if e != nil {
			return draft, e
		}
		if body == "" {
			continue
		}
		switch name {
		case "IDENTITY.md":
			if m := identityLine.FindStringSubmatch(body); m != nil {
				name := strings.TrimSpace(strings.TrimRight(m[1], "*"))
				if !strings.HasPrefix(name, "(") && len([]rune(name)) <= 40 {
					draft.Name = name
				}
			}
			draft.Soul = body
		case "SOUL.md", "AGENTS.md":
			draft.Soul = strings.TrimSpace(draft.Soul + "\n\n" + body)
		default:
			draft.Notes = append(draft.Notes, body)
		}
	}
	for _, folder := range []string{"memory", "skills"} {
		if fi, e := root.Lstat(folder); os.IsNotExist(e) {
			continue
		} else if e != nil || !fi.IsDir() {
			return draft, errors.New("导入目录包含无效链接")
		}
		err = fs.WalkDir(root.FS(), folder, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if strings.Count(p, "/") > 3 || strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if folder == "memory" && strings.HasSuffix(p, ".md") {
				v, e := read(p)
				if v != "" {
					draft.Notes = append(draft.Notes, v)
				}
				return e
			}
			if folder == "skills" && d.Name() == "SKILL.md" {
				key := filepath.Base(filepath.Dir(p))
				v, e := read(p)
				if e != nil {
					return e
				}
				if !skillFolder.MatchString(key) || draft.Skills[key] != "" || len(v) > MaxSoul {
					return fmt.Errorf("技能 %s 重名、名称无效或超过 16 KiB", key)
				}
				if v != "" {
					draft.Skills[key] = v
				}
			}
			return nil
		})
		if err != nil {
			return draft, err
		}
	}
	if draft.Soul == "" && len(draft.Notes) == 0 && len(draft.Skills) == 0 {
		return draft, errors.New("未找到 OpenClaw 工作区或 Hermes 档案中的人设、记忆或技能")
	}
	if draft.Name == "" {
		draft.Name = filepath.Base(filepath.Clean(dir))
	}
	return draft, nil
}

// Install a new folder by one rename, never replacing an existing contact.
func (s *Store) CreateFrom(id string, src DirectoryBot) (Bot, error) {
	if err := ValidID(id); err != nil {
		return Bot{}, err
	}
	d := Def{ID: id, Version: 1, Name: strings.TrimSpace(src.Name), Source: SourceSelf, Home: s.Device, Brain: Brain{Runtime: "index"}, Tools: []string{"memory_read", "memory_write"}, Triggers: append([]Trigger{{Kind: "chat"}, {Kind: "card"}}, src.Schedule...), Hands: Hands{Sandbox: true, Devices: "home", Workspaces: "ask", Concurrency: 1}}
	if src.Imported {
		if credentialLine.MatchString(src.Soul) || slices.ContainsFunc(src.Notes, func(s string) bool { return credentialLine.MatchString(s) }) {
			return Bot{}, errors.New("导入内容含疑似凭据，请先移除")
		}
		d.Source = SourceImported
	}
	if strings.TrimSpace(src.Soul) == "" || len(src.Soul) > MaxSoul {
		return Bot{}, errors.New("请填写人设，最多 16 KiB")
	}
	if err := Validate(d); err != nil {
		return Bot{}, err
	}
	var n OwnerNotes
	for _, v := range src.Notes {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if len(v) > 8192 {
			return Bot{}, errors.New("单条记忆超过 8 KiB，请先拆分")
		}
		n.Revision++
		n.Entries = append(n.Entries, Note{n.Revision, v})
	}
	if len(n.Entries) > 200 || len(n.Context()) > 32<<10 {
		return Bot{}, errors.New("记忆超过 200 条或 32 KiB，请减少导入内容")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return Bot{}, err
	}
	if _, err := os.Lstat(s.dir(id)); !os.IsNotExist(err) {
		return Bot{}, errors.New("这个 Bot 编号已存在")
	}
	temp, err := os.MkdirTemp(s.Dir, ".new-")
	if err != nil {
		return Bot{}, err
	}
	defer os.RemoveAll(temp)
	stage := Store{Dir: temp, Device: s.Device}
	for key, v := range src.Skills {
		if !skillFolder.MatchString(key) || !filepath.IsLocal(key) {
			return Bot{}, errors.New("无效的技能目录名")
		}
		if err = fsutil.WriteFile(filepath.Join(stage.dir(id), "skills", key, "SKILL.md"), []byte(v), 0600); err != nil {
			return Bot{}, err
		}
		d.Skills = append(d.Skills, key)
	}
	slices.Sort(d.Skills)
	if _, err = stage.Put(d, src.Soul); err != nil {
		return Bot{}, err
	}
	if len(n.Entries) > 0 {
		if err = fsutil.WriteJSON(filepath.Join(stage.dir(id), "memory", "owner.json"), n, 0600); err != nil {
			return Bot{}, err
		}
	}
	if err = os.Rename(stage.dir(id), s.dir(id)); err != nil {
		return Bot{}, err
	}
	return s.Get(id)
}

// ImportFolders enumerates profiles only inside the directory chosen by the
// owner. Reading the profile's documents is a separate preview step.
func ImportFolders(dir string) ([]string, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("请选择工作目录的绝对路径")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	folder := func(p string) bool { fi, e := root.Lstat(p); return e == nil && fi.IsDir() }
	var found []string
	add := func(p string) {
		if len(found) >= 100 || !folder(p) {
			return
		}
		for _, file := range []string{"SOUL.md", "IDENTITY.md", "AGENTS.md", "USER.md", "MEMORY.md", "memories", "memory", "skills"} {
			if f, e := root.Lstat(filepath.Join(p, file)); e == nil && (f.IsDir() || f.Mode().IsRegular()) {
				found = append(found, filepath.Join(dir, p))
				return
			}
		}
	}
	add(".")
	for _, parent := range []string{".", "workspace", "profiles"} {
		if !folder(parent) {
			continue
		}
		list, e := fs.ReadDir(root.FS(), parent)
		if e != nil {
			return nil, e
		}
		for _, f := range list {
			name := f.Name()
			if !f.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			if parent == "." && name != "workspace" && !strings.HasPrefix(name, "workspace-") {
				continue
			}
			if parent == "workspace" && (name == "skills" || name == "memory" || name == "memories") {
				continue
			}
			add(filepath.Join(parent, name))
		}
	}
	if len(found) == 0 {
		return nil, errors.New("没有找到可导入的人设、记忆或技能说明")
	}
	return found, nil
}

// ImportHomes are the folders OpenClaw and Hermes keep their agents in on
// this device, those that exist: the environment's own choice first, then
// the usual places (OpenClaw's under its earlier names too).
func ImportHomes(home string, getenv func(string) string) []string {
	hermes := getenv("HERMES_HOME")
	if hermes == "" {
		hermes = filepath.Join(home, ".hermes")
	} else if up := filepath.Dir(filepath.Clean(hermes)); filepath.Base(up) == "profiles" {
		hermes = filepath.Dir(up) // it named one profile
	}
	var found []string
	for _, places := range [][]string{
		{getenv("OPENCLAW_STATE_DIR"), filepath.Join(home, ".openclaw"), filepath.Join(home, ".clawdbot"), filepath.Join(home, ".moltbot")},
		{hermes},
	} {
		for _, p := range places {
			if fi, err := os.Stat(p); filepath.IsAbs(p) && err == nil && fi.IsDir() {
				found = append(found, p)
				break
			}
		}
	}
	return found
}
