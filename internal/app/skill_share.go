package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/skillshare"
)

// Skills shared by link: one or more of them go as a single document to the
// bucket or Gist artifacts are published to, and come in from a link somebody
// else made. What is uploaded or installed is the snapshot that was reviewed.

// SharedSkill is one skill of a share, and where it was read from.
type SharedSkill struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// SkillShare is one live share of this device's.
type SkillShare struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Skills      []SharedSkill         `json:"skills"`
	Digest      string                `json:"digest"`
	Publication artifacts.Publication `json:"publication"`
	CreatedAt   time.Time             `json:"createdAt"`
	UpdatedAt   time.Time             `json:"updatedAt"`
}

// SkillSharePlan is what a share would upload, for review.
type SkillSharePlan struct {
	Bundles  []*SkillBundle
	Findings []skillshare.Finding
	Digest   string

	dirs   []string
	skills []skillshare.Skill
}

// SharedSkills is what a link holds, checked.
type SharedSkills struct {
	Link, Name string
	CreatedAt  time.Time
	Bundles    []*SkillBundle
}

// SkillBundleFile is one file of a bundle, for a list.
type SkillBundleFile struct {
	Path         string
	Size         int
	Script, Text bool
}

// Files lists what is in the bundle.
func (b *SkillBundle) Files() []SkillBundleFile {
	out := make([]SkillBundleFile, 0, len(b.files))
	for _, f := range b.files {
		v := f.shared()
		out = append(out, SkillBundleFile{Path: f.path, Size: len(f.data), Script: v.Script(), Text: v.Text()})
	}
	return out
}

// FileText is the start of one text file, at most limit bytes of it.
func (b *SkillBundle) FileText(path string, limit int) (text string, cut bool) {
	for _, f := range b.files {
		if f.path == path && f.shared().Text() {
			if len(f.data) <= limit {
				return string(f.data), false
			}
			return strings.ToValidUTF8(string(f.data[:limit]), ""), true
		}
	}
	return "", false
}

func (f skillAsset) shared() skillshare.File {
	return skillshare.File{Path: f.path, Data: f.data, Exec: f.mode&0o111 != 0}
}

func (a *App) skillSharesPath() string { return filepath.Join(a.Layout.Root, "skill-shares.json") }

// SkillShares are the live shares, the newest first.
func (a *App) SkillShares() ([]SkillShare, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	list, err := a.readSkillShares()
	slices.SortStableFunc(list, func(x, y SkillShare) int { return y.UpdatedAt.Compare(x.UpdatedAt) })
	return list, err
}

func (a *App) readSkillShares() ([]SkillShare, error) {
	var list []SkillShare
	if err := fsutil.ReadJSON(a.skillSharesPath(), &list); err != nil {
		return nil, fmt.Errorf("分享记录读不出来：%w", err)
	}
	return list, nil
}

// editSkillShares rewrites the record under the lock.
func (a *App) editSkillShares(edit func([]SkillShare) []SkillShare) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	list, err := a.readSkillShares()
	if err != nil {
		return err
	}
	return fsutil.WriteJSON(a.skillSharesPath(), edit(list), 0o600)
}

var errSkillShareSecret = errors.New("文件里有密钥或令牌，已停止分享。请先把它们从文件里删掉，再重新检查")

// Blocked reports that what would go out holds a secret: it is not shared.
func (p *SkillSharePlan) Blocked() bool {
	return slices.ContainsFunc(p.Findings, skillshare.Finding.Blocking)
}

// PlanSkillShare reads the skills in dirs and looks for secrets in them.
// Nothing leaves the device.
func (a *App) PlanSkillShare(wsID string, dirs []string) (*SkillSharePlan, error) {
	a.rememberProjectSecrets(wsID)
	p := &SkillSharePlan{dirs: slices.Clone(dirs)}
	for _, dir := range dirs {
		b, err := ReadSkillBundle(dir)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", filepath.Base(dir), err)
		}
		sk := skillshare.Skill{Name: b.Name, Description: b.Description}
		for _, f := range b.files {
			sk.Files = append(sk.Files, f.shared())
		}
		p.Bundles, p.skills = append(p.Bundles, b), append(p.skills, sk)
		p.Findings = append(p.Findings, skillshare.Scan(sk, a.RedactProjectSecrets)...)
	}
	_, digest, err := skillshare.Encode("", time.Time{}, p.skills)
	if err != nil {
		return nil, err
	}
	p.Digest = digest
	return p, nil
}

// PublishSkillShare uploads a reviewed plan: to the target shown (it fails if
// the settings changed since), or over the share named by updateID, whose link
// stays. unread reports a copy people without the user's keys cannot read.
func (a *App) PublishSkillShare(ctx context.Context, p *SkillSharePlan, name string, shown artifacts.PublishConfig, updateID string) (share SkillShare, unread bool, err error) {
	if st, err := a.Settings(); err != nil {
		return share, false, err
	} else if st.More.PublishOff {
		return share, false, errors.New("发布到网上已在设置里关闭")
	}
	if p.Blocked() {
		return share, false, errSkillShareSecret
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = p.Bundles[0].Name
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	now := time.Now().UTC()
	var prev *artifacts.Publication
	if updateID != "" {
		list, err := a.SkillShares()
		if err != nil {
			return share, false, err
		}
		i := slices.IndexFunc(list, func(v SkillShare) bool { return v.ID == updateID })
		if i < 0 {
			return share, false, errors.New("这个分享已经撤回了")
		}
		share, prev = list[i], &list[i].Publication
	} else {
		var id [8]byte
		if _, err := rand.Read(id[:]); err != nil {
			return share, false, err
		}
		share = SkillShare{ID: hex.EncodeToString(id[:]), CreatedAt: now}
	}
	doc, digest, err := skillshare.Encode(name, now, p.skills)
	if err != nil {
		return share, false, err
	}
	target := shown.Target
	if prev != nil {
		target = prev.Target
	}
	page, err := sharePageFor(target, name, now, p)
	if err != nil {
		return share, false, err
	}
	pub, err := a.Artifacts.PublishFile(ctx, artifacts.FileUpload{
		Title: "Alcove 技能：" + name, Folder: "skills", Name: skillshare.FileName,
		ContentType: "application/json; charset=utf-8", Data: doc, Page: page,
	}, shown, prev)
	if err != nil {
		return share, false, err
	}
	share.Name, share.Digest, share.Publication, share.UpdatedAt = name, digest, pub, now
	share.Skills = nil
	for i, b := range p.Bundles {
		share.Skills = append(share.Skills, SharedSkill{Name: b.Name, Dir: p.dirs[i]})
	}
	err = a.editSkillShares(func(list []SkillShare) []SkillShare {
		list = slices.DeleteFunc(list, func(v SkillShare) bool { return v.ID == share.ID })
		return append(list, share)
	})
	if err != nil {
		if prev == nil {
			// Without its record it could never be taken back.
			if rerr := a.Artifacts.RetractFile(context.WithoutCancel(ctx), pub); rerr != nil {
				return share, false, fmt.Errorf("已上传，但没能记下来，也没能撤回（%v），请自己删除 %s：%w", rerr, pub.URL, err)
			}
		}
		return share, false, err
	}
	return share, pub.Target == artifacts.TargetS3 && !a.Artifacts.PublicFile(ctx, pub), nil
}

// RetractSkillShare deletes the published copy, then its record.
func (a *App) RetractSkillShare(ctx context.Context, id string) error {
	list, err := a.SkillShares()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(v SkillShare) bool { return v.ID == id })
	if i < 0 {
		return nil
	}
	if err := a.Artifacts.RetractFile(ctx, list[i].Publication); err != nil {
		return err
	}
	return a.ForgetSkillShare(id)
}

// ForgetSkillShare drops the record of a share and leaves what is online.
func (a *App) ForgetSkillShare(id string) error {
	return a.editSkillShares(func(list []SkillShare) []SkillShare {
		return slices.DeleteFunc(list, func(v SkillShare) bool { return v.ID == id })
	})
}

// skillFetcher reads links over the network the user set up.
func (a *App) skillFetcher(ctx context.Context) skillshare.Fetcher {
	f := skillshare.Fetcher{RoundTripper: a.SkillLinks}
	if a.ChatLinks.Proxy != nil {
		if proxy := a.ChatLinks.Proxy(ctx); proxy != nil {
			f.Proxy = func(u *url.URL) (*url.URL, error) { return proxy(u) }
		}
	}
	return f
}

// OpenSkillShare reads what link holds, for review. Nothing is installed.
func (a *App) OpenSkillShare(ctx context.Context, link string) (*SharedSkills, error) {
	if inner, ok := skillshare.FromDeepLink(link); ok {
		link = inner
	}
	u, err := skillshare.CheckLink(link)
	if err != nil {
		return nil, err
	}
	link = u.String()
	pkg, err := a.skillFetcher(ctx).Fetch(ctx, link)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "alcove-shared-skills-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	out := &SharedSkills{Link: link, Name: pkg.Name, CreatedAt: pkg.CreatedAt}
	for _, sk := range pkg.Skills {
		// Through a folder, so that the bundle and its digest are exactly
		// those of the same skill read from disk: an update compares them.
		dir := filepath.Join(tmp, sk.Name)
		for _, f := range sk.Files {
			dst := filepath.Join(dir, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return nil, err
			}
			mode := os.FileMode(0o600)
			if f.Exec {
				mode = 0o700
			}
			if err := writeSkillFile(dst, f.Data, mode); err != nil {
				return nil, err
			}
		}
		b, err := ReadSkillBundle(dir)
		if err != nil {
			return nil, err
		}
		if b.Name != sk.Name || len(b.files) != len(sk.Files) {
			return nil, errors.New("内容和清单对不上，可能下载不完整或被改过")
		}
		b.Origin.Repo, b.Origin.Subdir, b.Origin.Commit, b.Origin.Share = link, sk.Name, pkg.Digest, true
		out.Bundles = append(out.Bundles, b)
	}
	return out, nil
}

// SkillInstallTargets are the folders a skill can go into: this workspace's
// and the clients'.
func (a *App) SkillInstallTargets(wsID string) ([]AgentTarget, error) {
	targets, err := a.AgentTargets()
	if err != nil {
		return nil, err
	}
	out := []AgentTarget{}
	own := a.SkillRoot(SkillPersonal, "", "")
	if dir := a.SkillRoot(SkillWorkspace, "", wsID); dir != "" {
		out = append(out, AgentTarget{Name: "当前工作区", Skills: dir})
	}
	for _, t := range targets {
		if t.Skills == own {
			out = slices.Insert(out, 0, t)
		} else if t.Skills != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

// InstallSharedSkill installs a bundle of a link into t. One that came from
// the same link is updated, as long as nobody changed it here; any other of
// that name is left alone. backup is where the replaced one went.
func (a *App) InstallSharedSkill(b *SkillBundle, t AgentTarget) (backup string, err error) {
	dir := filepath.Join(t.Skills, b.Name)
	row := AgentSkill{Target: t, Skill: Skill{Name: b.Name, Dir: dir}}
	if err := fsutil.ReadJSON(a.receiptPath(dir), &row.Origin); err != nil {
		return "", err
	}
	if row.Origin.Share && row.Origin.Repo == b.Origin.Repo && dirExists(dir) {
		if row.Origin.Digest == b.Origin.Digest {
			if local, err := ReadSkillBundle(dir); err == nil && local.Origin.Digest == b.Origin.Digest {
				return "", nil // the same already
			}
		}
		return a.InstallAgentSkill(b, t, &row)
	}
	return a.InstallAgentSkill(b, t, nil)
}

// CheckAgentSkillUpdates is CheckSkillUpdates for skills from share links too.
func (a *App) CheckAgentSkillUpdates(ctx context.Context, rows []AgentSkill) (map[string]*SkillBundle, error) {
	found, err := CheckSkillUpdates(ctx, rows)
	links := map[string][]AgentSkill{}
	for _, row := range rows {
		if row.Origin.Share {
			links[row.Origin.Repo] = append(links[row.Origin.Repo], row)
		}
	}
	problems := []error{err}
	for _, link := range slices.Sorted(maps.Keys(links)) {
		got, err := a.OpenSkillShare(ctx, link)
		for _, row := range links[link] {
			if err != nil {
				problems = append(problems, fmt.Errorf("%s：%w", row.Skill.Name, err))
				continue
			}
			i := slices.IndexFunc(got.Bundles, func(b *SkillBundle) bool { return b.Name == row.Origin.Subdir })
			switch {
			case i < 0:
				problems = append(problems, fmt.Errorf("%s：分享链接里已经没有这个技能", row.Skill.Name))
			case got.Bundles[i].Origin.Digest != row.Origin.Digest:
				found[row.Skill.Dir] = got.Bundles[i]
			}
		}
	}
	return found, errors.Join(problems...)
}

// CheckAgentSkillUpdate is the same for one skill, nil when it is current.
func (a *App) CheckAgentSkillUpdate(ctx context.Context, row AgentSkill) (*SkillBundle, error) {
	found, err := a.CheckAgentSkillUpdates(ctx, []AgentSkill{row})
	return found[row.Skill.Dir], err
}
