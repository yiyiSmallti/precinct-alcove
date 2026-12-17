package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// ProjectOptions are the choices made for one project (a workspace), kept in
// Settings.Projects by workspace id. The zero value follows this device's
// settings. What a project already keeps elsewhere stays there: its name in
// workspaces.json, the copies' defaults, scripts and trust in
// worktree-projects, its secrets and MCP servers in their own files.
type ProjectOptions struct {
	Icon  string `json:"icon,omitempty"`  // a name of the window's project icons
	Color string `json:"color,omitempty"` // "#rrggbb"

	// Runtime and Permission are what the user's new tasks start with.
	Runtime    string `json:"runtime,omitempty"`
	Permission string `json:"permission,omitempty"`

	// The author of commits made in the project; both or neither.
	AuthorName  string `json:"authorName,omitempty"`
	AuthorEmail string `json:"authorEmail,omitempty"`
	// SkipHooks leaves Git hooks out of Alcove's own Git operations.
	SkipHooks bool `json:"skipHooks,omitempty"`

	FormatOnSave  string `json:"formatOnSave,omitempty"` // "", "on" or "off"
	FormatCommand string `json:"formatCommand,omitempty"`

	// BrowserPage is the profile new browser tabs open in: "" as the browser's
	// settings say, "shared", "workspace" or "profile:<name>".
	BrowserPage string `json:"browserPage,omitempty"`

	// IssueSource and IssueTarget are the tracker and the repository, team
	// or project in it this project's issues are in.
	IssueSource string `json:"issueSource,omitempty"`
	IssueTarget string `json:"issueTarget,omitempty"`

	// KeepCopies leaves the project's checkouts out of automatic cleaning.
	KeepCopies bool `json:"keepCopies,omitempty"`
}

// Project is workspace id's options.
func (s Settings) Project(id string) ProjectOptions { return s.Projects[id] }

// SetProject replaces workspace id's options. The map is copied: snapshots of
// the settings being saved in the background share it.
func (s *Settings) SetProject(id string, o ProjectOptions) {
	if s.Projects[id] == o {
		return
	}
	next := maps.Clone(s.Projects)
	if next == nil {
		next = map[string]ProjectOptions{}
	}
	if o == (ProjectOptions{}) {
		delete(next, id)
	} else {
		next[id] = o
	}
	s.Projects = next
}

// ProjectRuntime is the executor the user's new tasks in workspace id start
// with: the project's own, else the default.
func (s Settings) ProjectRuntime(id string) string {
	if kind := s.Project(id).Runtime; kind != "" {
		return alrt.NormalizeKind(kind)
	}
	return s.RuntimeFor("")
}

// ProjectPermission is the same for the tier.
func (s Settings) ProjectPermission(id string) string {
	if tier := s.Project(id).Permission; tier != "" {
		return permission.Norm(tier)
	}
	return permission.Norm(s.DefaultPermission)
}

// ProjectEditor is the editor settings with the project's formatter in them.
func (s Settings) ProjectEditor(id string) EditorSettings {
	e, o := s.Editor, s.Project(id)
	if o.FormatOnSave != "" {
		e.FormatOnSave = o.FormatOnSave == "on"
	}
	if o.FormatCommand != "" {
		e.FormatCommand = o.FormatCommand
	}
	return e
}

// GitConfig are the options before a git command that give a project's commits
// their author and leave its hooks out. Nothing is written to the repository.
func (o ProjectOptions) GitConfig() []string {
	var args []string
	if o.AuthorName != "" && o.AuthorEmail != "" {
		for _, who := range []string{"user", "author", "committer"} {
			args = append(args, "-c", who+".name="+o.AuthorName, "-c", who+".email="+o.AuthorEmail)
		}
	}
	if o.SkipHooks {
		args = append(args, "-c", "core.hooksPath="+os.DevNull)
	}
	return args
}

// gitEnv gives commits made by the project's tasks and terminals the author.
func (o ProjectOptions) gitEnv() []string {
	if o.AuthorName == "" || o.AuthorEmail == "" {
		return nil
	}
	return []string{"GIT_AUTHOR_NAME=" + o.AuthorName, "GIT_AUTHOR_EMAIL=" + o.AuthorEmail,
		"GIT_COMMITTER_NAME=" + o.AuthorName, "GIT_COMMITTER_EMAIL=" + o.AuthorEmail}
}

// CheckCommitAuthor refuses an author Git would not take as it is written.
func CheckCommitAuthor(name, email string) error {
	if name == "" && email == "" {
		return nil
	}
	if name == "" || email == "" {
		return errors.New("姓名和邮箱要一起填")
	}
	bad := func(r rune) bool { return r == '<' || r == '>' || unicode.IsControl(r) }
	if strings.ContainsFunc(name+email, bad) || strings.ContainsFunc(email, unicode.IsSpace) || !strings.Contains(email, "@") {
		return errors.New("姓名或邮箱的格式不对")
	}
	return nil
}

// projectOptions reads workspace id's options; none when the settings cannot
// be read.
func (a *App) projectOptions(id string) ProjectOptions {
	st, _ := a.Settings()
	return st.Project(id)
}

// projectTier narrows tier to the project's own when that is stricter: what a
// plugin or an agent starts never gets more than the project's new tasks do,
// and a wider project does not widen it.
func (a *App) projectTier(id, tier string) string {
	if own := a.projectOptions(id).Permission; own != "" {
		return permission.Min(permission.Norm(own), tier)
	}
	return tier
}

// forgetProject drops what is kept for a removed workspace besides its
// secrets. The repository's own file stays while another workspace uses it.
func (a *App) forgetProject(w *workspace.Workspace) error {
	st, err := a.Settings()
	if err == nil {
		if _, ok := st.Projects[w.ID]; ok {
			st.SetProject(w.ID, ProjectOptions{})
			err = a.SaveSettings(st)
		}
	}
	return errors.Join(err, a.forgetMCPWorkspace(w.ID), a.forgetProjectFile(w))
}

func (a *App) forgetMCPWorkspace(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	changed := false
	for i := range f.Servers {
		if containsString(f.Servers[i].Off, id) {
			f.Servers[i].Off, changed = setMembership(f.Servers[i].Off, id, false), true
		}
	}
	for key, off := range f.PluginOff {
		if !containsString(off, id) {
			continue
		}
		changed = true
		if off = setMembership(off, id, false); len(off) == 0 {
			delete(f.PluginOff, key)
		} else {
			f.PluginOff[key] = off
		}
	}
	if !changed {
		return nil
	}
	return a.writeMCPFile(f)
}

// RenameWorkspace gives a workspace another name here and on the devices
// showing this one. Its folder keeps its own.
func (a *App) RenameWorkspace(id, name string) error {
	if err := a.Workspaces.Rename(id, name); err != nil {
		return err
	}
	a.broadcastStateChanged("workspace.renamed")
	return nil
}

func projectRoot(w *workspace.Workspace) string {
	if root, err := worktree.Available(w.Dir); err == nil {
		return root
	}
	return w.Dir
}

func (a *App) forgetProjectFile(w *workspace.Workspace) error {
	path := a.projectFile(projectRoot(w))
	projectWrite.Lock()
	defer projectWrite.Unlock()
	if _, err := os.Stat(path); err != nil {
		return nil // none, as for most projects
	}
	others, err := a.Workspaces.All()
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID != w.ID && a.projectFile(projectRoot(&o)) == path {
			return nil
		}
	}
	for _, name := range []string{path, path + ".bak"} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// DefaultWorktreeDefaults are the copies' defaults of a project that set none.
func DefaultWorktreeDefaults() WorktreeDefaults {
	return WorktreeDefaults{Auto: true, Prefix: "alcove/"}
}

// EditWorktreeDefaults changes the copies' defaults and the user's own scripts
// of a repository, writing only what edit changed.
func (a *App) EditWorktreeDefaults(root string, edit func(*WorktreeDefaults)) error {
	cur, err := a.WorktreeDefaults(root)
	if err != nil {
		return err
	}
	next := cur
	edit(&next)
	next.Base, next.Prefix = strings.TrimSpace(next.Base), strings.TrimSpace(next.Prefix)
	values := map[string]any{}
	if next.Base != cur.Base {
		if next.Base != "" {
			if _, err := worktree.ResolveBase(root, next.Base); err != nil {
				return err
			}
		}
		values["base"] = next.Base
	}
	if next.Prefix != cur.Prefix || next.GitUser != cur.GitUser {
		if err := worktree.ValidateOptions(root, worktree.Options{Prefix: next.Prefix, GitUser: next.GitUser}); err != nil {
			return err
		}
		values["prefix"], values["gitUser"] = next.Prefix, next.GitUser
	}
	if next.Auto != cur.Auto {
		values["auto"] = next.Auto
	}
	if next.SkipSetup != cur.SkipSetup {
		values["skipSetup"] = next.SkipSetup
	}
	for _, script := range []struct{ key, old, now string }{{"setup", cur.Setup, next.Setup}, {"archive", cur.Archive, next.Archive}} {
		if script.old == script.now {
			continue
		}
		if len(script.now) > 65536 || strings.ContainsRune(script.now, 0) {
			return errors.New("脚本过长或含有无效字符")
		}
		values[script.key] = script.now
	}
	if len(values) == 0 {
		return nil
	}
	return a.updateProject(root, values)
}

// withOwnScripts puts the user's own scripts for the repository in place of
// the ones it ships. They are in the preview and the digest, so they are
// approved the way the repository's are.
func (a *App) withOwnScripts(root string, p *worktree.Project) (*worktree.Project, error) {
	own, err := a.WorktreeDefaults(root)
	if err != nil || strings.TrimSpace(own.Setup) == "" && strings.TrimSpace(own.Archive) == "" {
		return p, err
	}
	if p == nil {
		p = &worktree.Project{}
	}
	for _, script := range []struct {
		name, text string
		into       *string
	}{{"创建脚本", own.Setup, &p.Scripts.Setup}, {"归档脚本", own.Archive, &p.Scripts.Archive}} {
		if strings.TrimSpace(script.text) == "" {
			continue
		}
		*script.into = script.text
		p.Preview += "\n项目设置里的" + script.name + "（代替项目自带的）\n" + script.text + "\n"
	}
	p.Preview = strings.TrimPrefix(p.Preview, "\n")
	p.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(p.Digest+"\x00"+own.Setup+"\x00"+own.Archive)))
	return p, nil
}

// ProjectTrust is where a repository's configuration stands: None when it has
// nothing to run, share or copy, else Review when it waits for the user.
type ProjectTrust struct {
	None   bool
	Review *WorktreeReview
}

// ProjectTrust looks at what a new copy from the default base would run.
func (a *App) ProjectTrust(root string) (ProjectTrust, error) {
	def, err := a.WorktreeDefaults(root)
	if err != nil {
		return ProjectTrust{}, err
	}
	ref := def.Base
	if ref == "" {
		ref = "HEAD"
	}
	commit, err := worktree.ResolveBase(root, ref)
	if err != nil {
		return ProjectTrust{}, err
	}
	p, err := a.reviewedProject(setupReview(root, ref, commit))
	var review *WorktreeReview
	if errors.As(err, &review) {
		return ProjectTrust{Review: review}, nil
	}
	return ProjectTrust{None: err == nil && p == nil}, err
}

// DistrustProject takes back the approval of a repository's configuration:
// the next copy asks again.
func (a *App) DistrustProject(root string) error {
	return a.updateProject(root, map[string]any{"trusted": "", "trustedConfig": ""})
}
