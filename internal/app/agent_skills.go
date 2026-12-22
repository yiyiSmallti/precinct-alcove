package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type SkillOrigin struct {
	Repo, Subdir, Commit, Digest string
	// Share marks a skill from a share link: Repo is the link.
	Share bool `json:",omitempty"`
}

type AgentSkill struct {
	Target AgentTarget
	Skill  Skill
	Origin SkillOrigin
}

// The receipt is local to Alcove. Copying or exporting a skill must not
// disclose private checkout locations or turn a foreign receipt into trust.
func (a *App) receiptPath(dir string) string {
	return filepath.Join(a.Layout.Root, "skill-origins", fmt.Sprintf("%x.json", sha256.Sum256([]byte(dir))))
}

func (a *App) ScanAgentSkills() ([]AgentSkill, error) {
	targets, err := a.AgentTargets()
	if err != nil {
		return nil, err
	}
	var rows []AgentSkill
	var warnings []error
	for _, t := range targets {
		if t.Skills == "" {
			continue
		}
		entries, err := os.ReadDir(t.Skills)
		if err != nil && !os.IsNotExist(err) {
			warnings = append(warnings, err)
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			dir := filepath.Join(t.Skills, e.Name())
			info, err := os.Lstat(filepath.Join(dir, "SKILL.md"))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			row := AgentSkill{Target: t, Skill: Skill{Name: e.Name(), Dir: dir}}
			a.readSkillMeta(&row.Skill)
			if err := fsutil.ReadJSON(a.receiptPath(dir), &row.Origin); err != nil {
				warnings = append(warnings, err)
			}
			rows = append(rows, row)
		}
	}
	return rows, errors.Join(warnings...)
}

type skillAsset struct {
	path string
	data []byte
	mode os.FileMode
}
type SkillBundle struct {
	Name, Description string
	Origin            SkillOrigin
	files             []skillAsset
	size              int
}

func (b *SkillBundle) Summary() string {
	return fmt.Sprintf("%d 个文件 · %d KB", len(b.files), (b.size+1023)/1024)
}

func (b *SkillBundle) Contents() string {
	var names []string
	for _, f := range b.files {
		names = append(names, f.path)
	}
	return strings.Join(names, "、")
}

// One snapshot drives review, export and installation. Never follow a link
// supplied by a repository; keep executable bits for skill scripts.
func ReadSkillBundle(dir string) (*SkillBundle, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	doc := filepath.Join(resolved, "SKILL.md")
	if st, err := os.Lstat(doc); err != nil || !st.Mode().IsRegular() {
		return nil, ErrSkillNoFile
	}
	fields, body := readSkillFront(doc)
	name := fields["name"]
	if name == "" {
		name = filepath.Base(dir)
	}
	if len(name) > 64 || !skillNameRe.MatchString(name) || !filepath.IsLocal(name) {
		return nil, ErrSkillName
	}
	bundle := &SkillBundle{Name: name, Description: fields["description"]}
	if bundle.Description == "" {
		bundle.Description = firstLine(body)
	}
	hash := sha256.New()
	const maxSize = 32 << 20
	err = filepath.WalkDir(resolved, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == resolved {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("技能含链接或特殊文件：%s", d.Name())
		}
		rel, err := filepath.Rel(resolved, path)
		if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(filepath.ToSlash(rel), "\\:") {
			return errors.New("技能文件名无效")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(maxSize-bundle.size+1)))
		if err != nil {
			return err
		}
		bundle.size += len(data)
		if bundle.size > maxSize || len(bundle.files) >= 2000 {
			return errors.New("单个技能不能超过 32 MB 或 2000 个文件")
		}
		mode := os.FileMode(0600)
		if st.Mode()&0111 != 0 {
			mode = 0700
		}
		bundle.files = append(bundle.files, skillAsset{filepath.ToSlash(rel), data, mode})
		fmt.Fprintf(hash, "%q %o %x\n", rel, mode, sha256.Sum256(data))
		return nil
	})
	if err != nil {
		return nil, err
	}
	bundle.Origin.Digest = fmt.Sprintf("%x", hash.Sum(nil))
	return bundle, nil
}

func (b *SkillBundle) Export(path string) error {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range b.files {
		h := &zip.FileHeader{Name: b.Name + "/" + f.path, Method: zip.Deflate}
		h.SetMode(f.mode)
		out, err := w.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err = out.Write(f.data); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	// The save dialog has asked before replacing a file.
	return fsutil.WriteFile(path, buf.Bytes(), 0600)
}

func writeSkillFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (a *App) InstallAgentSkill(b *SkillBundle, t AgentTarget, update *AgentSkill) (string, error) {
	if !filepath.IsAbs(t.Skills) || !skillNameRe.MatchString(b.Name) || !filepath.IsLocal(b.Name) || len(b.files) == 0 {
		return "", ErrSkillName
	}
	root := t.Skills
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(filepath.Dir(root), ".alcove-skill-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for _, asset := range b.files {
		dst := filepath.Join(stage, asset.path)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return "", err
		}
		if err := writeSkillFile(dst, asset.data, asset.mode); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	dst := filepath.Join(root, b.Name)
	var backup string
	if update == nil {
		for _, p := range []string{dst, filepath.Join(root, disabledDir, b.Name)} {
			if _, err := os.Lstat(p); err == nil {
				return "", ErrSkillTaken
			} else if !os.IsNotExist(err) {
				return "", err
			}
		}
	} else {
		if dst != update.Skill.Dir || update.Origin.Repo == "" || update.Origin.Repo != b.Origin.Repo || update.Origin.Subdir != b.Origin.Subdir {
			return "", errors.New("更新来源或名称发生变化")
		}
		info, err := os.Lstat(dst)
		if err != nil || !info.IsDir() {
			return "", errors.New("技能目录已改变")
		}
		local, err := ReadSkillBundle(dst)
		if err != nil || local.Origin.Digest != update.Origin.Digest {
			return "", errors.New("本地文件已修改，已停止更新")
		}
		// Keep the old tree outside the agent's scan root.
		backup = stage + "-backup"
		if err := os.Rename(dst, backup); err != nil {
			return "", err
		}
	}
	if err := os.Rename(stage, dst); err != nil {
		if backup != "" {
			if e := os.Rename(backup, dst); e != nil {
				return backup, fmt.Errorf("请从 %s 恢复：%w", backup, e)
			}
		}
		return "", err
	}
	receipt := a.receiptPath(dst)
	if _, err := os.Stat(receipt); b.Origin.Repo != "" || err == nil {
		if err := fsutil.WriteJSON(receipt, b.Origin, 0600); err != nil {
			return backup, fmt.Errorf("已安装，但无法记录更新来源：%w", err)
		}
	}
	return backup, nil
}

// Clone into an isolated directory. Do not run user filters, ask for
// credentials, recurse into submodules or accept remote helper syntax. The
// note names skills in the repository that cannot be installed.
func GitSkillBundles(ctx context.Context, repo string) (bundles []*SkillBundle, note string, err error) {
	repo = strings.TrimSpace(repo)
	if skillShorthand.MatchString(repo) {
		repo = "https://github.com/" + repo
	}
	u, err := url.Parse(repo)
	local := filepath.IsAbs(repo)
	if !local && (err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "") {
		return nil, "", errors.New("请填写不含令牌的 HTTPS Git 地址、GitHub 的「用户/仓库」或本地仓库绝对路径")
	}
	tmp, err := os.MkdirTemp("", "alcove-git-skills-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	root := filepath.Join(tmp, "repo")
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = tmp
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if !strings.HasPrefix(strings.ToUpper(k), "GIT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		protocol := "https"
		if local {
			protocol = "file"
		}
		cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="+protocol, "GIT_LFS_SKIP_SMUDGE=1")
		b, err := cmd.Output()
		if err != nil {
			return "", errors.New("无法读取 Git 仓库，请检查 Git、仓库地址和网络。私有仓库请先克隆到本机，再填本地路径")
		}
		return strings.TrimSpace(string(b)), nil
	}
	if _, err := git("clone", "--depth=1", "--no-local", "--single-branch", "--no-tags", "--", repo, root); err != nil {
		return nil, "", err
	}
	commit, err := git("-C", root, "rev-parse", "HEAD")
	if err != nil {
		return nil, "", err
	}
	var skipped []string
	total := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.Name() != "SKILL.md" || !d.Type().IsRegular() {
			return nil
		}
		dir := filepath.Dir(path)
		sub, _ := filepath.Rel(root, dir)
		b, err := ReadSkillBundle(dir)
		if err != nil {
			skipped = append(skipped, filepath.ToSlash(sub)+"："+err.Error())
			return nil
		}
		total += b.size
		if total > 96<<20 || len(bundles) >= 500 {
			return errors.New("仓库中的技能总量超过限制")
		}
		b.Origin.Repo, b.Origin.Subdir, b.Origin.Commit = repo, filepath.ToSlash(sub), commit
		bundles = append(bundles, b)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(skipped) > 0 {
		note = "已跳过 " + strings.Join(skipped, "；")
	}
	if len(bundles) == 0 && note != "" {
		return nil, "", errors.New("没有可安装的技能。" + note)
	}
	if len(bundles) == 0 {
		return nil, "", ErrSkillNoFile
	}
	return bundles, note, nil
}

var skillShorthand = regexp.MustCompile(`^[\w-]+/[\w.-]+$`)

// CheckSkillUpdates looks for newer versions of the skills installed from
// Git, reading each repository once. The answer is by skill directory.
func CheckSkillUpdates(ctx context.Context, rows []AgentSkill) (map[string]*SkillBundle, error) {
	found := map[string]*SkillBundle{}
	repos := map[string][]AgentSkill{}
	for _, row := range rows {
		if row.Origin.Repo != "" && !row.Origin.Share {
			repos[row.Origin.Repo] = append(repos[row.Origin.Repo], row)
		}
	}
	var problems []error
	for _, repo := range slices.Sorted(maps.Keys(repos)) {
		list, _, err := GitSkillBundles(ctx, repo)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s：%w", repo, err))
			continue
		}
		for _, row := range repos[repo] {
			i := slices.IndexFunc(list, func(b *SkillBundle) bool { return b.Origin.Subdir == row.Origin.Subdir })
			switch {
			case i < 0:
				problems = append(problems, fmt.Errorf("%s：原仓库已没有这个技能", row.Skill.Name))
			case list[i].Origin.Digest != row.Origin.Digest:
				found[row.Skill.Dir] = list[i]
			}
		}
	}
	return found, errors.Join(problems...)
}

func CheckSkillUpdate(ctx context.Context, row AgentSkill) (*SkillBundle, error) {
	found, err := CheckSkillUpdates(ctx, []AgentSkill{row})
	return found[row.Skill.Dir], err
}

// RemoveAgentSkill takes a skill out of a client, into the trash. Where the
// client has only a link, the link goes and the shared folder stays.
func (a *App) RemoveAgentSkill(row AgentSkill) error {
	dir := row.Skill.Dir
	if row.Target.Skills == "" || filepath.Dir(dir) != filepath.Clean(row.Target.Skills) || !fileExists(filepath.Join(dir, "SKILL.md")) {
		return errors.New("技能目录已改变，请重新扫描")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.moveToTrash(dir); err != nil {
		return err
	}
	if err := os.Remove(a.receiptPath(dir)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
