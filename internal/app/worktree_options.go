package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type WorktreeDefaults struct {
	Auto    bool   `json:"auto"`
	GitUser bool   `json:"gitUser"`
	Prefix  string `json:"prefix"`
	Base    string `json:"base"`
	// SkipSetup makes new copies without the project's scripts, shared
	// folders and copy rules. Setup and Archive are the user's own scripts,
	// in place of the project's.
	SkipSetup bool   `json:"skipSetup"`
	Setup     string `json:"setup"`
	Archive   string `json:"archive"`
}

type WorktreeDraft = worktree.Draft

var errPendingCopy = errors.New("独立副本尚未创建，请在本机继续任务并确认项目配置")

func draftOptions(d WorktreeDraft, def WorktreeDefaults) worktree.Options {
	base := strings.TrimSpace(d.Base)
	if base == "" {
		base = def.Base
	}
	return worktree.Options{Base: base, Branch: strings.TrimSpace(d.Branch), Prefix: def.Prefix, GitUser: def.GitUser, Sparse: sparseDirs(d.Sparse)}
}

// sparseDirs are the directories list names; "/" is the whole repository, as
// none is.
func sparseDirs(list string) []string {
	if strings.TrimSpace(list) == "/" {
		return nil
	}
	return strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == '，' || r == '\n' })
}

var projectWrite sync.Mutex

func (a *App) projectFile(root string) string {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.Join(a.Layout.Root, "worktree-projects", fmt.Sprintf("%x.json", sha256.Sum256([]byte(filepath.Clean(root)))))
}

// WorktreeDefaults is how tasks of the project at root get their copies: the
// settings' defaults, under what the project was set to on its own.
func (a *App) WorktreeDefaults(root string) (WorktreeDefaults, error) {
	s, err := a.Settings()
	if err != nil {
		return DefaultWorktreeDefaults(), err
	}
	return a.WorktreeDefaultsUnder(root, s.Git)
}

// WorktreeDefaultsUnder is WorktreeDefaults with g for the settings.
func (a *App) WorktreeDefaultsUnder(root string, g GitOptions) (WorktreeDefaults, error) {
	d := g.worktreeDefaults()
	var own struct{ Base *string }
	if err := fsutil.ReadJSON(a.projectFile(root), &own); err != nil {
		return d, err
	}
	if own.Base == nil && d.Base != "" {
		// One default for every repository: not all of them have it.
		if _, err := worktree.ResolveBase(root, d.Base); err != nil {
			d.Base = ""
		}
	}
	err := fsutil.ReadJSON(a.projectFile(root), &d)
	return d, err
}

func (a *App) updateProject(root string, values map[string]any) error {
	projectWrite.Lock()
	defer projectWrite.Unlock()
	path := a.projectFile(root)
	data := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &data); err != nil || data == nil {
			return errors.New("项目设置损坏，未覆盖")
		}
		if err := fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	for k, v := range values {
		data[k], err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	return fsutil.WriteJSON(path, data, 0600)
}

func (a *App) SaveWorktreeDefaults(root string, d WorktreeDefaults, draft WorktreeDraft) error {
	if d.Auto || draft.Once {
		if err := worktree.ValidateOptions(root, draftOptions(draft, d)); err != nil {
			return err
		}
		if draft.Base != "" && d.Base != "" {
			if err := worktree.ValidateOptions(root, worktree.Options{Base: d.Base}); err != nil {
				return err
			}
		}
	}
	// What is as it was stays the settings' to change.
	old, err := a.WorktreeDefaults(root)
	if err != nil {
		return err
	}
	own := map[string]any{}
	if d.Base != old.Base {
		own["base"] = d.Base
	}
	if d.Auto != old.Auto {
		own["auto"] = d.Auto
	}
	if d.Prefix != old.Prefix || d.GitUser != old.GitUser {
		own["prefix"], own["gitUser"] = d.Prefix, d.GitUser
	}
	if len(own) == 0 {
		return nil
	}
	return a.updateProject(root, own)
}

// A review is returned before creation or removal. The UI retries the operation
// after approval, outside the task store and shared checkout locks.
type WorktreeReview struct {
	Root, Preview, Digest, Base string
	source, commit, revision    string
	config                      string
	archiveInfo                 *worktree.Info
	approval                    *archiveApproval
	Archive                     bool
}

func (*WorktreeReview) Error() string { return "需要先确认信任项目配置" }

// A command may delegate to any file in the checkout (package scripts,
// Makefiles, etc.). Trust the pinned commit, not just the command string.
func (r *WorktreeReview) read(a *App) (*worktree.Project, error) {
	p, err := worktree.ReadProjectAt(r.source, r.commit)
	if err == nil {
		p, err = a.withOwnScripts(r.Root, p)
	}
	if err != nil || p == nil || r.Archive && p.Scripts.Archive == "" {
		return nil, err
	}
	if r.Archive {
		head, err := worktree.ArchiveHead(r.Root, r.archiveInfo)
		if err != nil {
			return nil, err
		}
		if r.revision != "" && head != r.revision {
			return nil, errors.New("副本提交已更改，请重新确认")
		}
		r.revision = head
		r.Base = r.archiveInfo.Branch + " · " + head
	}
	r.config = p.Digest
	p.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(p.Digest+"\x00"+r.revision)))
	return p, nil
}

type archiveApproval struct{ digest string }

func (a *App) TrustWorktree(r *WorktreeReview) error {
	p, err := r.read(a)
	if err != nil {
		return err
	}
	if p == nil || p.Digest != r.Digest {
		return errors.New("项目配置已更改，请重新确认")
	}
	if r.Archive {
		// The executor may have edited the checkout since setup. Never
		// carry approval of this deletion to another checkout or setup.
		r.approval = &archiveApproval{p.Digest}
		a.archiveApprovals.Store(r.archiveInfo.Path, r.approval)
		return nil
	}
	return a.updateProject(r.Root, map[string]any{"trusted": p.Digest, "trustedConfig": r.config})
}

// Drop unused approvals when a later review in the same removal is refused.
func (a *App) EndWorktreeReview(r *WorktreeReview) {
	if r.approval != nil {
		a.archiveApprovals.CompareAndDelete(r.archiveInfo.Path, r.approval)
	}
}

func (a *App) reviewedProject(r *WorktreeReview) (*worktree.Project, error) {
	p, err := r.read(a)
	if err != nil || p == nil {
		return nil, err
	}
	r.Preview, r.Digest = p.Preview, p.Digest
	if r.Archive {
		if approved, ok := a.archiveApprovals.Load(r.archiveInfo.Path); ok {
			if approved.(*archiveApproval).digest == p.Digest {
				return p, nil
			}
		}
		return nil, r
	}
	var saved struct{ Trusted, TrustedConfig string }
	if err := fsutil.ReadJSON(a.projectFile(r.Root), &saved); err != nil {
		return nil, err
	}
	if saved.Trusted == p.Digest {
		return p, nil
	}
	// Commits the project has merged need no new answer while the commands
	// are the approved ones. A pull request's are not in the default branch.
	if saved.TrustedConfig == r.config && worktree.InDefaultBranch(r.Root, r.revision) {
		return p, nil
	}
	return nil, r
}

// setupReview is the review of what a copy from ref, at commit, would run.
func setupReview(root, ref, commit string) *WorktreeReview {
	review := &WorktreeReview{Root: root, source: root, Base: ref + " · " + commit, revision: commit}
	if ref != "HEAD" {
		review.commit = commit
	}
	return review
}

// PrepareDesktopWorktree is deliberately separate from plugin, bot and remote
// creation. Only a local user can opt into repository-authored host scripts.
func (a *App) PrepareDesktopWorktree(w *workspace.Workspace, id string, d WorktreeDraft) (*worktree.Info, error) {
	return a.PrepareDesktopWorktreeContext(context.Background(), w, id, d)
}

func (a *App) PrepareDesktopWorktreeContext(ctx context.Context, w *workspace.Workspace, id string, d WorktreeDraft) (*worktree.Info, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.OwnerName() != workspace.Personal {
		return nil, noWorktree(w)
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return nil, err
	}
	rel, err := worktree.Rel(root, w.Dir)
	if err != nil {
		return nil, err
	}
	def, err := a.WorktreeDefaults(root)
	if err != nil {
		return nil, err
	}
	settings, err := a.Settings()
	if err != nil {
		return nil, err
	}
	parent, err := a.worktreeParent(root, settings.Git)
	if err != nil {
		return nil, err
	}
	a.updateMain(ctx, w, root, settings.Git)
	opts := draftOptions(d, def)
	if strings.TrimSpace(d.Sparse) == "" && strings.TrimSpace(settings.Git.Sparse) != "" {
		ref := opts.Base
		if ref == "" {
			ref = "HEAD"
		}
		opts.Sparse = worktree.DirsIn(root, ref, sparseDirs(settings.Git.Sparse))
	}
	d.SkipSetup = d.SkipSetup || def.SkipSetup
	var p *worktree.Project
	if !d.SkipSetup {
		ref := opts.Base
		if ref == "" {
			ref = "HEAD"
		}
		opts.Base, err = worktree.ResolveBase(root, ref)
		if err != nil {
			return nil, err
		}
		p, err = a.reviewedProject(setupReview(root, ref, opts.Base))
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if settings.Git.NameBranches && opts.Branch == "" && d.Topic != "" {
		opts.Name = a.branchFor(ctx, d.Topic, settings)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := worktree.CreateTask(root, parent, id, rel, opts)
	if err != nil {
		return nil, err
	}
	info.Placed = a.placed(parent)
	info.ProjectSetup = !d.SkipSetup
	if d.Stack != "" {
		info.Stack = &worktree.Stack{Task: d.Stack, Branch: strings.TrimSpace(d.Base)}
	}
	if err := ctx.Err(); err != nil {
		return info, err
	}
	if p != nil {
		// A script can leave valuable work behind, even on failure. Keep the
		// checkout attached to the task and do not start the executor.
		if err := p.Populate(root, info); err != nil {
			return info, err
		}
		if err := p.RunContext(ctx, root, info, false); err != nil {
			return info, err
		}
	}
	return info, nil
}

func (a *App) reviewArchive(root string, info *worktree.Info) (*worktree.Project, error) {
	if !info.ProjectSetup {
		return nil, nil
	}
	return a.reviewedProject(&WorktreeReview{Root: root, source: archiveSource(root, info), Archive: true, archiveInfo: info})
}

func (a *App) archiveProject(root string, info *worktree.Info) error {
	p, err := a.reviewArchive(root, info)
	if err != nil || p == nil {
		return err
	}
	v, ok := a.archiveApprovals.LoadAndDelete(info.Path)
	if !ok || v.(*archiveApproval).digest != p.Digest {
		return errors.New("归档确认已失效，请重新移除")
	}
	return p.Run(root, info, true)
}

func (a *App) ReadWorktreeLink(dir, link, token string) (forge.Reference, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	src, err := forge.ResolveSource(ctx, dir, link)
	if err != nil {
		return forge.Reference{}, err
	}
	key := fmt.Sprintf("worktree-source-%x", sha256.Sum256([]byte(src.API)))
	save := token != ""
	if !save {
		b, err := a.Creds.Secrets.Get(key)
		if err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return forge.Reference{}, err
		}
		token = string(b)
	}
	ref, err := src.Read(ctx, dir, token)
	if err == nil && save {
		err = a.Creds.Secrets.Set(key, []byte(token))
	}
	return ref, err
}
