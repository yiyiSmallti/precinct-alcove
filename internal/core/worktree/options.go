package worktree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Draft is persisted with the task until it owns a checkout.
type Draft struct {
	Base      string `json:"base,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Sparse    string `json:"sparse,omitempty"`
	SkipSetup bool   `json:"skipSetup,omitempty"`
	Once      bool   `json:"once,omitempty"`
	// Topic is the work in the user's words, for a branch named after it.
	Topic string `json:"topic,omitempty"`
	// Stack is the task whose branch Base is, when the new task stacks on
	// it: its pull request then goes to that branch, not the default one.
	Stack string `json:"stack,omitempty"`
}

type Options struct {
	Base, Branch, Prefix string
	// Name is the branch under the prefix; "" is the checkout's own name.
	Name    string
	Sparse  []string
	GitUser bool
}

func validBranch(root, branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") || branch == "HEAD" {
		return errors.New("分支名无效")
	}
	if _, err := git(root, "check-ref-format", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("分支名无效：%s", branch)
	}
	return nil
}

func (o Options) branchName(root, name string) string {
	if manual := strings.TrimSpace(o.Branch); manual != "" {
		return manual
	}
	raw := o.Prefix
	if o.GitUser {
		raw, _ = git(root, "config", "user.name")
	}
	parts := strings.FieldsFunc(strings.TrimSpace(raw), func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return name
	}
	prefix := strings.Join(parts, "/")
	if o.GitUser && validBranch(root, prefix) != nil {
		return name
	}
	return prefix + "/" + name
}

// A manual name bypasses the project prefix. Never reuse an existing branch.
func CreateTask(root, parent, name, rel string, o Options) (*Info, error) {
	if name == "" || filepath.Base(name) != name || !filepath.IsLocal(name) || name == "." {
		return nil, errors.New("副本名无效")
	}
	branch := o.branchName(root, name)
	if o.Name != "" {
		if named := o.branchName(root, o.Name); validBranch(root, named) == nil {
			branch = named
		}
	}
	if err := validBranch(root, branch); err != nil {
		return nil, err
	}
	folder := name
	if o.Base == "" {
		o.Base = "HEAD"
	}
	if strings.HasPrefix(o.Base, "-") {
		return nil, errors.New("基线无效")
	}
	dirs := make([]string, 0, len(o.Sparse))
	for _, d := range o.Sparse {
		d = relativePath(d)
		if d == "" || strings.ContainsAny(d, "*?[]") {
			return nil, errors.New("只检出部分目录时，请填写仓库内的相对目录")
		}
		dirs = append(dirs, d)
	}
	if len(dirs) > 0 && rel != "" && rel != "." {
		dirs = append(dirs, rel)
	}
	// A crash can leave a checkout no task record knows. Keep it on disk and
	// use a free folder, so sending the task again still works.
	for n := 2; n <= 1000; n++ {
		if _, err := os.Lstat(filepath.Join(parent, folder)); os.IsNotExist(err) {
			break
		}
		folder = fmt.Sprintf("%s-%d", name, n)
	}
	for n := 1; n <= 1000; n++ {
		candidate := branch
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d", branch, n)
		}
		if _, err := git(root, "show-ref", "--quiet", "--verify", "refs/heads/"+candidate); err == nil {
			continue
		}
		info, err := createAt(root, parent, folder, candidate, o.Base, dirs)
		if err != nil {
			return nil, err
		}
		info.Rel = rel
		if rel != "." && rel != "" {
			if st, err := os.Stat(info.Dir()); !safePath(info.Path, rel) || err != nil || !st.IsDir() {
				return nil, errors.Join(errors.New("所选基线中没有工作区目录"), Remove(info, root, true))
			}
		}
		return info, nil
	}
	return nil, errors.New("找不到可用的分支名")
}

func checkoutSparse(root string, info *Info, dirs []string) error {
	// Git enables extensions.worktreeConfig in the common configuration.
	common, err := CommonDir(root)
	if err != nil {
		return err
	}
	if enabled, _ := git(root, "config", "--local", "--bool", "extensions.worktreeConfig"); enabled != "true" {
		if err := backupConfig(filepath.Join(common, "config")); err != nil {
			return err
		}
		if err := backupConfig(filepath.Join(common, "config.worktree")); err != nil {
			return err
		}
	}
	if _, err := git(info.Path, append([]string{"sparse-checkout", "set", "--cone", "--"}, dirs...)...); err != nil {
		return err
	}
	_, err = git(info.Path, "checkout", info.Branch)
	return err
}

func backupConfig(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path+".alcove.bak", b, 0600)
}

// No includes, aliases, helpers or other commands from writable metadata.
func safeSparseConfig(path string) bool {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1024 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	section := ""
	for _, line := range strings.Split(strings.ToLower(string(b)), "\n") {
		line = strings.TrimSpace(line)
		switch line {
		case "":
		case "[core]", "[index]":
			section = line
		case "sparsecheckout = true", "sparsecheckoutcone = true":
			if section != "[core]" {
				return false
			}
		case "sparse = false":
			if section != "[index]" {
				return false
			}
		default:
			return false
		}
	}
	return section != ""
}

type Checkout struct{ Path, Branch, Head string }

func Catalog(root string) ([]string, []Checkout, error) {
	b, err := gitBytes(root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, nil, err
	}
	var list []Checkout
	for _, rec := range strings.Split(string(b), "\x00\x00") {
		var item Checkout
		for _, field := range strings.Split(rec, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				item.Path = filepath.FromSlash(value)
			case "HEAD":
				item.Head = value
			case "branch":
				item.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		}
		if item.Path != "" && item.Head != "" && canonical(item.Path) != canonical(root) {
			list = append(list, item)
		}
	}
	refs, err := git(root, "for-each-ref", "--format=%(refname:short)", "refs/heads", "refs/remotes")
	return strings.Fields(refs), list, err
}

// ValidateOptions checks both the one-off choice and the project default
// before the composer is dismissed.
func ValidateOptions(root string, o Options) error {
	auto := o
	auto.Branch = ""
	if err := validBranch(root, auto.branchName(root, "chat-0000")); err != nil {
		return err
	}
	if o.Branch != "" {
		if err := validBranch(root, o.Branch); err != nil {
			return err
		}
	}
	if o.Base != "" {
		if _, err := ResolveBase(root, o.Base); err != nil {
			return err
		}
	}
	for _, d := range o.Sparse {
		if relativePath(d) == "" || strings.ContainsAny(d, "*?[]") {
			return errors.New("只检出部分目录时，请填写仓库内的相对目录")
		}
	}
	return nil
}

// ResolveBase pins the tree inspected for setup to the commit we will use.
func ResolveBase(root, ref string) (string, error) {
	sha, err := git(root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil || !isHex(sha) || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("找不到基线 %s，请填写本地可用的分支或提交", ref)
	}
	return sha, nil
}

// InDefaultBranch reports whether origin's default branch, as last fetched,
// contains the commit. False when it is not known.
func InDefaultBranch(root, sha string) bool {
	ref, err := git(root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil || !isHex(sha) || !strings.HasPrefix(ref, "refs/remotes/origin/") {
		return false
	}
	_, err = git(root, "merge-base", "--is-ancestor", sha, ref)
	return err == nil
}

// WritableForTask is what an executor's sandbox may write in the shared
// .git to commit on the task's branch: GitWritable without its refs/heads/alcove
// directories, and the branch's own ref, reflog and their lock files. With
// the directory an executor made branches of its own, and could write other
// tasks' (2026-12-18). A file grant cannot make a directory, and packing
// refs removes refs/heads/alcove once no loose ref is left in it, so the
// branch's directories are made here, at each launch.
func WritableForTask(info *Info, common string) (GitPaths, error) {
	g, err := gitPaths(info.Path, common)
	if err != nil || info.Branch == "" {
		return g, err
	}
	branch := info.Branch
	if relativePath(branch) != branch || strings.ContainsRune(branch, os.PathListSeparator) {
		return GitPaths{}, errors.New("无效的任务分支路径")
	}
	for _, dir := range []string{"refs/heads", "logs/refs/heads"} {
		for _, suffix := range []string{"", ".lock"} {
			if !safePath(g.Common, dir+"/"+branch+suffix) {
				return GitPaths{}, errors.New("任务分支路径含链接")
			}
		}
		path := filepath.Join(g.Common, dir, branch)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return GitPaths{}, err
		}
		for _, suffix := range []string{"", ".lock"} {
			g.Files = append(g.Files, path+suffix)
			g.Paths = append(g.Paths, path+suffix)
		}
	}
	return g, nil
}
