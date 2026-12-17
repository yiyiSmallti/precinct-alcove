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
}

type WorktreeDraft struct {
	Base, Branch, Sparse string
	SkipSetup, Once      bool
}

func (d WorktreeDraft) options(def WorktreeDefaults) worktree.Options {
	base := strings.TrimSpace(d.Base)
	if base == "" {
		base = def.Base
	}
	return worktree.Options{Base: base, Branch: strings.TrimSpace(d.Branch), Prefix: def.Prefix, GitUser: def.GitUser, Sparse: strings.FieldsFunc(d.Sparse, func(r rune) bool { return r == ',' || r == '，' || r == '\n' })}
}

var projectWrite sync.Mutex

func (a *App) projectFile(root string) string {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.Join(a.Layout.Root, "worktree-projects", fmt.Sprintf("%x.json", sha256.Sum256([]byte(filepath.Clean(root)))))
}

func (a *App) WorktreeDefaults(root string) (WorktreeDefaults, error) {
	d := WorktreeDefaults{Auto: true, Prefix: "alcove/"}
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
		if err := worktree.ValidateOptions(root, draft.options(d)); err != nil {
			return err
		}
		if draft.Base != "" && d.Base != "" {
			if err := worktree.ValidateOptions(root, worktree.Options{Base: d.Base}); err != nil {
				return err
			}
		}
	}
	return a.updateProject(root, map[string]any{"base": d.Base, "prefix": d.Prefix, "auto": d.Auto, "gitUser": d.GitUser})
}

// A review is returned before creation or removal. The UI retries the operation
// after approval, outside the task store and shared checkout locks.
type WorktreeReview struct {
	Root, Preview, Digest, Base string
	source, commit              string
	Archive                     bool
}

func (*WorktreeReview) Error() string { return "需要先确认信任项目配置" }

func (a *App) TrustWorktree(r *WorktreeReview) error {
	p, err := worktree.ReadProjectAt(r.source, r.commit)
	if err != nil {
		return err
	}
	if p == nil || p.Digest != r.Digest {
		return errors.New("项目配置已更改，请重新确认")
	}
	return a.updateProject(r.Root, map[string]any{"trusted": p.Digest})
}

func (a *App) reviewedProject(root, source, base, commit string, archive bool) (*worktree.Project, error) {
	p, err := worktree.ReadProjectAt(source, commit)
	if err != nil || p == nil {
		return nil, err
	}
	if archive && p.Scripts.Archive == "" {
		return nil, nil
	}
	var saved struct{ Trusted string }
	if err := fsutil.ReadJSON(a.projectFile(root), &saved); err != nil {
		return nil, err
	}
	if saved.Trusted != p.Digest {
		return nil, &WorktreeReview{Root: root, source: source, commit: commit, Preview: p.Preview, Digest: p.Digest, Base: base, Archive: archive}
	}
	return p, nil
}

// PrepareDesktopWorktree is deliberately separate from plugin, bot and remote
// creation. Only a local user can opt into repository-authored host scripts.
func (a *App) PrepareDesktopWorktree(w *workspace.Workspace, id string, d WorktreeDraft) (*worktree.Info, error) {
	if w.OwnerName() != workspace.Personal {
		return nil, errors.New("挂载的工作区不能用独立副本")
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
	opts := d.options(def)
	var p *worktree.Project
	if !d.SkipSetup {
		ref := opts.Base
		if ref != "" && ref != "HEAD" {
			opts.Base, err = worktree.ResolveBase(root, ref)
			if err != nil {
				return nil, err
			}
		} else {
			opts.Base = ""
		}
		p, err = a.reviewedProject(root, root, ref, opts.Base, false)
		if err != nil {
			return nil, err
		}
	}
	info, err := worktree.CreateTask(root, a.Layout.Worktrees(), id, rel, opts)
	if err != nil {
		return nil, err
	}
	info.ProjectSetup = !d.SkipSetup
	if p != nil {
		// A script can leave valuable work behind, even on failure. Keep the
		// checkout attached to the task and do not start the executor.
		if err := p.Populate(root, info); err != nil {
			return info, err
		}
		if err := p.Run(root, info, false); err != nil {
			return info, err
		}
	}
	return info, nil
}

func (a *App) archiveProject(root string, info *worktree.Info) error {
	if !info.ProjectSetup {
		return nil
	}
	source := root
	for _, name := range []string{"alcove.yaml", "orca.yaml"} {
		if _, err := os.Lstat(filepath.Join(info.Path, name)); !os.IsNotExist(err) {
			source = info.Path
			break
		}
	}
	p, err := a.reviewedProject(root, source, info.Branch, "", true)
	if err != nil || p == nil {
		return err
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
