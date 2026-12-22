package app

// Skill management (the 「技能」 page): the skills of the personal context
// (paths.Layout.PersonalHome/skills), of a workspace's .agents/skills, and
// the ones the plugins enabled there bring (read-only). A skill is a folder
// with a SKILL.md at its top; a `/name` loads it for a turn
// (termsess.RuntimeSkills, precinct-index lib/context.js context.js).
//
// Turning a skill off keeps it off the runtimes' skill roots: the roots are
// scanned for <root>/<name>/SKILL.md only, so a personal or workspace skill
// is moved into the root's .disabled folder (and back), and a plugin's skill
// (whose package is read-only) is left out of an overlay directory built for
// the launch, which holds only the skills that are on.

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// The scopes a skill belongs to.
const (
	SkillPersonal  = "personal"  // the personal context
	SkillWorkspace = "workspace" // the workspace's .agents/skills
	SkillPlugin    = "plugin"    // a plugin's alcove.skillDirs
)

// disabledDir holds the skills of a root that are turned off.
const disabledDir = ".disabled"

// skillNameRe is a name a `/name` can load: lowercase words joined by '-'
// (termsess's runtimeSkillName).
var skillNameRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Errors the skills page shows as is.
var (
	ErrSkillName   = errors.New("技能名只能用小写字母、数字和连字符，例如 quarter-report")
	ErrSkillTaken  = errors.New("同名的技能已经在了")
	ErrSkillRead   = errors.New("这是插件带来的技能，只能停用")
	ErrSkillNoFile = errors.New("这个文件夹里没有 SKILL.md")
)

// Skill is one skill of one scope.
type Skill struct {
	Name        string   `json:"name"`        // the folder's name, what a `/name` loads
	Description string   `json:"description"` // SKILL.md's frontmatter, or its first line
	Title       string   `json:"title"`       // frontmatter name, when it has one
	Scope       string   `json:"scope"`       // SkillPersonal, SkillWorkspace or SkillPlugin
	Plugin      string   `json:"plugin"`      // the plugin, for SkillPlugin
	Dir         string   `json:"dir"`         // the skill's folder
	Enabled     bool     `json:"enabled"`
	Problems    []string `json:"problems"` // what keeps it from working well
}

// SkillFile is one entry of a skill's folder.
type SkillFile struct {
	Path string `json:"path"` // relative to the skill's folder, slash separated
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// skillRoot is one folder skills are read from.
type skillRoot struct {
	scope  string
	plugin string
	dir    string
}

// skillsOffPath is where the plugin skills turned off are recorded: their
// package is Alcove's to read, not to write, so the choice lives here.
func (a *App) skillsOffPath() string { return filepath.Join(a.Layout.Root, "skills.json") }

type skillsOff struct {
	// Disabled are the plugin skills turned off, "plugin|name" each.
	Disabled []string `json:"disabled"`
}

func pluginSkillKey(plugin, name string) string { return plugin + "|" + name }

// pluginSkillsOff are the plugin skills turned off, by pluginSkillKey.
func (a *App) pluginSkillsOff() map[string]bool {
	var st skillsOff
	_ = fsutil.ReadJSON(a.skillsOffPath(), &st)
	out := make(map[string]bool, len(st.Disabled))
	for _, k := range st.Disabled {
		out[k] = true
	}
	return out
}

// setPluginSkillOff turns a plugin's skill on or off and reports whether it
// changed, so that a launch is only given a new overlay when one is needed.
func (a *App) setPluginSkillOff(plugin, name string, off bool) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var st skillsOff
	if err := fsutil.ReadJSON(a.skillsOffPath(), &st); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	key := pluginSkillKey(plugin, name)
	var out []string
	for _, k := range st.Disabled {
		if k != key {
			out = append(out, k)
		}
	}
	if off {
		out = append(out, key)
	}
	sort.Strings(out)
	changed := len(out) != len(st.Disabled)
	if !changed {
		return false, nil
	}
	st.Disabled = out
	return true, fsutil.WriteJSON(a.skillsOffPath(), st, 0o600)
}

// skillRoots are the folders skills come from for workspace wsID, in the
// order a name is looked up: the workspace's, the personal context's, then
// each enabled plugin's (the order RuntimeCommands hands a runtime).
func (a *App) skillRoots(wsID string) ([]skillRoot, error) {
	var roots []skillRoot
	w, err := a.workspaces()
	if err != nil {
		return nil, err
	}
	var ws *workspace.Workspace
	if wsID != "" {
		for i := range w {
			if w[i].ID == wsID {
				ws = &w[i]
				break
			}
		}
	}
	if ws != nil {
		roots = append(roots, skillRoot{scope: SkillWorkspace, dir: filepath.Join(ws.Dir, ".agents", "skills")})
	}
	roots = append(roots, skillRoot{scope: SkillPersonal, dir: filepath.Join(a.Layout.PersonalHome(), "skills")})
	recs, err := a.Plugins.List() // sorted by plugin name
	if err != nil {
		return nil, err
	}
	prof := ""
	if ws != nil {
		prof = ws.Profile
	}
	kind, err := a.pluginWorkspaceKind(prof)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if !pluginEnabled(rec, kind) {
			continue
		}
		root := a.Plugins.PackageDir(rec)
		if root == "" {
			continue
		}
		for _, rel := range rec.SkillDirs {
			dir, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(rel, `\`, "/"))))
			if err != nil {
				continue
			}
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				continue
			}
			roots = append(roots, skillRoot{scope: SkillPlugin, plugin: rec.Name, dir: dir})
		}
	}
	if own, err := a.builtinSkillRoot(); err == nil {
		roots = append(roots, skillRoot{scope: SkillPlugin, plugin: BuiltinSkills, dir: own})
	}
	return roots, nil
}

// workspaces is App.Workspaces.All with the store missing in tests read as
// none.
func (a *App) workspaces() ([]workspace.Workspace, error) {
	if a.Workspaces == nil {
		return nil, nil
	}
	return a.Workspaces.All()
}

// Skills are the skills of workspace wsID in every scope: off ones too, so
// that the page can turn them back on.
func (a *App) Skills(wsID string) ([]Skill, error) {
	roots, err := a.skillRoots(wsID)
	if err != nil {
		return nil, err
	}
	off := a.pluginSkillsOff()
	var out []Skill
	first := map[string]Skill{} // by folder name: the one a runtime loads
	for _, r := range roots {
		for _, s := range a.readSkillRoot(r, off) {
			if before, ok := first[s.Name]; ok {
				s.Problems = append(s.Problems, fmt.Sprintf("和「%s」里的 %s 同名，运行时用那一个", scopeTitle(before.Scope), before.Name))
			} else {
				first[s.Name] = s
			}
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return scopeOrder(out[i].Scope) < scopeOrder(out[j].Scope)
		}
		if out[i].Plugin != out[j].Plugin {
			return out[i].Plugin < out[j].Plugin
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func scopeOrder(scope string) int {
	switch scope {
	case SkillWorkspace:
		return 0
	case SkillPersonal:
		return 1
	}
	return 2
}

// scopeTitle is a scope's name on the page.
func scopeTitle(scope string) string {
	switch scope {
	case SkillWorkspace:
		return "当前工作区"
	case SkillPersonal:
		return "个人"
	}
	return "插件"
}

// readSkillRoot are the skills under one root, the ones under .disabled
// included and marked off.
func (a *App) readSkillRoot(r skillRoot, off map[string]bool) []Skill {
	var out []Skill
	if es, err := os.ReadDir(r.dir); err == nil {
		for _, e := range es {
			if !e.IsDir() || e.Name() == disabledDir {
				continue
			}
			out = append(out, a.skillOf(r, filepath.Join(r.dir, e.Name()), e.Name(), true, off))
		}
	}
	if es, err := os.ReadDir(filepath.Join(r.dir, disabledDir)); err == nil {
		for _, e := range es {
			if e.IsDir() {
				out = append(out, a.skillOf(r, filepath.Join(r.dir, disabledDir, e.Name()), e.Name(), false, off))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Enabled != out[j].Enabled {
			return out[i].Enabled
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// skillOf is the skill at dir, named name, with what a runtime would make of
// it and what is wrong with it.
func (a *App) skillOf(r skillRoot, dir, name string, enabled bool, off map[string]bool) Skill {
	s := Skill{Name: name, Scope: r.scope, Plugin: r.plugin, Dir: dir, Enabled: enabled}
	if r.scope == SkillPlugin {
		s.Enabled = enabled && !off[pluginSkillKey(r.plugin, name)]
	}
	a.readSkillMeta(&s)
	if !fileExists(filepath.Join(dir, "SKILL.md")) {
		s.Problems = append(s.Problems, "文件夹里没有 SKILL.md，运行时不会加载它")
	}
	return s
}

// readSkillMeta fills in what SKILL.md says of the skill, and what is off
// about its frontmatter.
func (a *App) readSkillMeta(s *Skill) {
	fields, bodyMissing := readSkillFront(filepath.Join(s.Dir, "SKILL.md"))
	s.Title = fields["name"]
	s.Description = fields["description"]
	if s.Description == "" {
		s.Description = firstLine(bodyMissing)
	}
	if fields["name"] == "" {
		s.Problems = append(s.Problems, "SKILL.md 的 frontmatter 缺 name")
	} else if fields["name"] != s.Name {
		s.Problems = append(s.Problems, fmt.Sprintf("frontmatter 的 name 是 %q，和文件夹名 %q 不同，`/%s` 用的是文件夹名", fields["name"], s.Name, s.Name))
	}
	if fields["description"] == "" {
		s.Problems = append(s.Problems, "SKILL.md 的 frontmatter 缺 description，运行时只能用开头一行当说明")
	}
	if !skillNameRe.MatchString(s.Name) {
		s.Problems = append(s.Problems, "文件夹名不能用 `/"+s.Name+"` 加载：只能用小写字母、数字和连字符")
	}
	if !fileExists(filepath.Join(s.Dir, "SKILL.md")) {
		return
	}
}

// readSkillFront is SKILL.md's frontmatter fields and its text after them.
func readSkillFront(path string) (map[string]string, string) {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out, ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return out, ""
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return out, text
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return out, ""
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return out, ""
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			continue // a block scalar's lines, a list's items
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.Index(v, " #"); i >= 0 && !strings.HasPrefix(v, `"`) && !strings.HasPrefix(v, "'") {
			v = strings.TrimSpace(v[:i])
		}
		v = strings.Trim(v, `"'`)
		out[strings.TrimSpace(k)] = v
	}
	return out, rest[end+len("\n---"):]
}

// firstLine is a markdown text's first line of words, for a description.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>-* "))
		if line != "" {
			if r := []rune(line); len(r) > 90 {
				line = string(r[:90]) + "…"
			}
			return line
		}
	}
	return ""
}

// SkillRoot is the folder a skill of scope belongs to: the workspace's
// .agents/skills, the personal context's skills/, or the package directory
// of the plugin that brings it. The page shows a skill's path relative to
// it.
func (a *App) SkillRoot(scope, plugin, wsID string) string {
	switch scope {
	case SkillWorkspace:
		all, err := a.workspaces()
		if err != nil {
			return ""
		}
		for _, w := range all {
			if w.ID == wsID {
				return filepath.Join(w.Dir, ".agents", "skills")
			}
		}
	case SkillPersonal:
		return filepath.Join(a.Layout.PersonalHome(), "skills")
	case SkillPlugin:
		if plugin == BuiltinSkills {
			root, _ := a.builtinSkillRoot()
			return root
		}
		recs, err := a.Plugins.List()
		if err != nil {
			return ""
		}
		for _, rec := range recs {
			if rec.Name == plugin {
				return a.Plugins.PackageDir(rec)
			}
		}
	}
	return ""
}

// SkillFiles lists a skill's folder, folders first, without what is never
// part of a skill (the version control and module folders).
func (a *App) SkillFiles(dir string) ([]SkillFile, error) {
	var out []SkillFile
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == dir {
			return nil
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "node_modules" || name == disabledDir) {
			return fs.SkipDir
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		if len(out) >= 400 {
			return fs.SkipAll
		}
		f := SkillFile{Path: filepath.ToSlash(rel), Dir: d.IsDir()}
		if fi, err := d.Info(); err == nil && !d.IsDir() {
			f.Size = fi.Size()
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// maxSkillFile is the most of a file the reader shows.
const maxSkillFile = 512 << 10

// SkillFileText is one file of a skill: its text, or why it cannot be shown.
func (a *App) SkillFileText(dir, rel string) (string, error) {
	p, err := insideDir(dir, rel)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return "", errors.New("这是一个文件夹")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSkillFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxSkillFile {
		return string(b[:maxSkillFile]) + "\n\n（文件太大，只显示前 512 KB）", nil
	}
	if looksBinary(b) {
		return "", fmt.Errorf("%s 不是文本文件，这里只能读文本", filepath.Base(p))
	}
	return string(b), nil
}

// looksBinary reports whether b is not text: a NUL in its first 8 KB.
func looksBinary(b []byte) bool {
	n := min(len(b), 8000)
	for _, c := range b[:n] {
		if c == 0 {
			return true
		}
	}
	return false
}

// insideDir joins rel to dir, refusing what would leave it.
func insideDir(dir, rel string) (string, error) {
	rel = filepath.FromSlash(rel)
	if !filepath.IsLocal(rel) {
		return "", errors.New("路径不在技能文件夹里")
	}
	return filepath.Join(dir, rel), nil
}

// writableSkillRoot is the folder a new skill of scope goes into, and the
// workspace it belongs to.
func (a *App) writableSkillRoot(scope, wsID string) (string, error) {
	switch scope {
	case SkillPersonal:
		return filepath.Join(a.Layout.PersonalHome(), "skills"), nil
	case SkillWorkspace:
		w, err := a.Workspaces.Find(wsID)
		if err != nil {
			return "", errors.New("先选一个工作区，再在工作区里建技能")
		}
		return filepath.Join(w.Dir, ".agents", "skills"), nil
	}
	return "", ErrSkillRead
}

// CreateSkill makes a new skill of scope with a SKILL.md skeleton, and
// reports its folder.
func (a *App) CreateSkill(scope, wsID, name, description string) (string, error) {
	name = strings.TrimSpace(name)
	if !skillNameRe.MatchString(name) {
		return "", ErrSkillName
	}
	root, err := a.writableSkillRoot(scope, wsID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, name)
	if _, err := os.Stat(dir); err == nil {
		return "", ErrSkillTaken
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	description = strings.TrimSpace(strings.ReplaceAll(description, "\n", " "))
	title := strings.ReplaceAll(name, "-", " ")
	body := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n# %s\n\n%s\n\n在这里写这个技能要做什么、按什么步骤做，以及要读哪些文件。\n", name, description, title, description)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// ImportSkill copies a skill into scope from src: a folder with a SKILL.md
// (at its top, or in a folder inside it) or a .zip of one. It reports the
// new folder.
func (a *App) ImportSkill(scope, wsID, src string) (string, error) {
	root, err := a.writableSkillRoot(scope, wsID)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		dir, err := skillDirIn(src)
		if err != nil {
			return "", err
		}
		name := filepath.Base(dir)
		if n := readSkillFrontFields(filepath.Join(dir, "SKILL.md"))["name"]; skillNameRe.MatchString(n) {
			name = n
		}
		if !skillNameRe.MatchString(name) {
			return "", ErrSkillName
		}
		dst := filepath.Join(root, name)
		if _, err := os.Stat(dst); err == nil {
			return "", ErrSkillTaken
		}
		if err := copyTree(dir, dst); err != nil {
			os.RemoveAll(dst)
			return "", err
		}
		return dst, nil
	}
	if !strings.EqualFold(filepath.Ext(src), ".zip") {
		return "", ErrSkillNoFile
	}
	tmp, err := os.MkdirTemp("", "alcove-skill-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := unzipInto(src, tmp); err != nil {
		return "", err
	}
	dir, err := skillDirIn(tmp)
	if err != nil {
		return "", err
	}
	name := filepath.Base(dir)
	if n := readSkillFrontFields(filepath.Join(dir, "SKILL.md"))["name"]; skillNameRe.MatchString(n) {
		name = n
	}
	if !skillNameRe.MatchString(name) {
		return "", ErrSkillName
	}
	dst := filepath.Join(root, name)
	if _, err := os.Stat(dst); err == nil {
		return "", ErrSkillTaken
	}
	if err := copyTree(dir, dst); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	return dst, nil
}

func readSkillFrontFields(path string) map[string]string {
	fields, _ := readSkillFront(path)
	return fields
}

// skillDirIn is the folder of a skill at or under dir: dir itself when it
// has a SKILL.md, else its only top-level folder that has one.
func skillDirIn(dir string) (string, error) {
	if fileExists(filepath.Join(dir, "SKILL.md")) {
		return dir, nil
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range es {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "__MACOSX" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if fileExists(filepath.Join(p, "SKILL.md")) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", ErrSkillNoFile
	}
	return "", errors.New("这个文件夹里有好几个技能，请导入其中一个")
}

// copyTree copies src into dst, links and special files left out.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case !d.Type().IsRegular():
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// unzipInto extracts the zip at path into dir, refusing what would leave it.
func unzipInto(path, dir string) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if !filepath.IsLocal(filepath.FromSlash(f.Name)) {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(f.Name))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			in.Close()
			return err
		}
		_, cerr := io.Copy(out, in)
		in.Close()
		if cerr == nil {
			cerr = out.Close()
		} else {
			out.Close()
		}
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

// DeleteSkill moves a skill's folder to the trash; a plugin's skill cannot
// be deleted, only turned off.
func (a *App) DeleteSkill(scope, plugin, dir string) error {
	if scope == SkillPlugin {
		return ErrSkillRead
	}
	if !filepath.IsLocal(filepath.Base(dir)) {
		return errors.New("路径不对")
	}
	if !fileExists(filepath.Join(dir, "SKILL.md")) && !dirExists(dir) {
		return fs.ErrNotExist
	}
	return a.moveToTrash(dir)
}

func dirExists(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

// SetSkillEnabled turns a skill on or off. A personal or workspace skill is
// moved into its root's .disabled folder and back; a plugin's is recorded
// here and left out of the overlay the launch gets.
func (a *App) SetSkillEnabled(scope, plugin, dir, name string, on bool) error {
	if scope == SkillPlugin {
		if !on {
			_, err := a.setPluginSkillOff(plugin, name, true)
			return err
		}
		_, err := a.setPluginSkillOff(plugin, name, false)
		return err
	}
	root := filepath.Dir(dir)
	if filepath.Base(root) == disabledDir {
		root = filepath.Dir(root)
	}
	off := filepath.Join(root, disabledDir)
	if on {
		if filepath.Base(filepath.Dir(dir)) != disabledDir {
			return nil // already on
		}
		return os.Rename(dir, filepath.Join(root, name))
	}
	if filepath.Base(filepath.Dir(dir)) == disabledDir {
		return nil // already off
	}
	if err := os.MkdirAll(off, 0o755); err != nil {
		return err
	}
	target := filepath.Join(off, name)
	if dirExists(target) {
		return ErrSkillTaken
	}
	return os.Rename(dir, target)
}

// systemTrashRoots are the trashes of the system's file manager; a test
// clears them so that its deletions stay in its own folder.
var systemTrashRoots = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, ".Trash")}
	case "linux":
		return []string{filepath.Join(home, ".local", "share", "Trash", "files")}
	}
	return nil
}

// a.moveToTrash puts dir in the system's trash, where the user can get it
// back; where there is none, it goes to Alcove's own 废纸篓 folder, which
// is under its data directory, rather than being deleted.
func (a *App) moveToTrash(dir string) error {
	roots := append(systemTrashRoots(), filepath.Join(a.Layout.Root, "trash"))
	for _, trash := range roots {
		if trash == "" {
			continue
		}
		if err := os.MkdirAll(trash, 0o700); err != nil {
			continue
		}
		if err := os.Rename(dir, uniquePath(trash, filepath.Base(dir))); err == nil {
			return nil
		}
	}
	return errors.New("没地方放删掉的技能，先别删")
}

// uniquePath is want inside dir, with " 2", " 3"… added if it is taken.
func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	for n := 2; ; n++ {
		if _, err := os.Stat(p); err != nil {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s %d", name, n))
	}
}

// SkillOverlayDir is where the skills a launch may load are gathered when a
// plugin skill is off: <RunDir>/skills/<key>, rebuilt when what it holds
// changes (its path depends only on that, so an unchanged set keeps a
// running runtime).
func (a *App) skillOverlay(source string, names []string) (string, error) {
	key := strings.Join(names, "\x00")
	path := filepath.Join(a.Layout.RunDir(), "skills", overlayKey(source, key))
	if dirExists(path) {
		return path, nil
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	for _, name := range names {
		src := filepath.Join(source, name)
		dst := filepath.Join(path, name)
		if err := linkTree(src, dst); err != nil {
			os.RemoveAll(path)
			return "", err
		}
	}
	return path, nil
}

// overlayKey names an overlay after what it holds.
func overlayKey(source string, names string) string {
	h := fnv1a(source + "\x00" + names)
	return fmt.Sprintf("%016x", h)
}

func fnv1a(s string) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	h := uint64(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return h
}

// linkTree makes dst a copy of src whose files are links to the originals,
// so that a skill edited under its plugin is read as it is now; where links
// are not possible the files are copied.
func linkTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case !d.Type().IsRegular():
			return nil
		}
		if err := os.Link(path, target); err == nil {
			return nil
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// pluginSkillDirOn is a plugin's skill folder with the skills turned off
// left out: the folder itself when none is off; an overlay of links to the
// ones still on (the plugin's package is Alcove's to read, not to write);
// "" when the whole folder is off.
func (a *App) pluginSkillDirOn(plugin, dir string) (string, error) {
	off := a.pluginSkillsOff()
	es, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var on []string
	for _, e := range es {
		if !e.IsDir() || !fileExists(filepath.Join(dir, e.Name(), "SKILL.md")) {
			continue
		}
		if !off[pluginSkillKey(plugin, e.Name())] {
			on = append(on, e.Name())
		}
	}
	switch {
	case len(on) == 0:
		return "", nil
	case len(on) == len(es):
		// Nothing off here (or only entries that are no skills).
		count := 0
		for _, e := range es {
			if e.IsDir() && fileExists(filepath.Join(dir, e.Name(), "SKILL.md")) {
				count++
			}
		}
		if count == len(on) {
			return dir, nil
		}
	}
	sort.Strings(on)
	return a.skillOverlay(dir, on)
}
