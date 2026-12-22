// Package worktree manages the git worktrees Alcove runs isolated tasks in.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Info is one task's worktree. Rel is the workspace folder relative to the
// repository root, so the process runs in filepath.Join(Path, Rel); Links
// are dependency links inside the worktree, relative to Path.
type Info struct {
	Name          string   `json:"name"`
	Path          string   `json:"path"`
	Branch        string   `json:"branch"`
	Base          string   `json:"base"`
	Rel           string   `json:"rel,omitempty"`
	Links         []string `json:"links,omitempty"`
	PrivateCopies []string `json:"privateCopies,omitempty"`
	ProjectSetup  bool     `json:"projectSetup,omitempty"`
	// Placed is set on a task's checkout Alcove made in a folder the settings
	// chose, rather than straight under the data directory's own.
	Placed bool `json:"placed,omitempty"`
	// Stack is the task this one stacks on, while it does.
	Stack *Stack `json:"stack,omitempty"`
}

// Stack is the layer a stacked task stands on: the task, and its branch the
// task started from and its pull request goes to.
type Stack struct {
	Task   string `json:"task"`
	Branch string `json:"branch"`
}

// Dir is the directory the task process runs in.
func (i *Info) Dir() string {
	if i.Rel == "" || i.Rel == "." {
		return i.Path
	}
	return filepath.Join(i.Path, filepath.FromSlash(i.Rel))
}

// gitArgs turns on core.longpaths on Windows: worktrees live deep in the
// data directory, where repository paths pass MAX_PATH ("Filename too long").
func gitArgs(args []string) []string {
	if runtime.GOOS == "windows" {
		return append([]string{"-c", "core.longpaths=true"}, args...)
	}
	return args
}

// git runs git in dir. It never prompts: a remote that wants a credential
// git has none for fails at once rather than waiting on a terminal no one
// sees.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", gitArgs(args)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return runGit(cmd, args)
}

func runGit(cmd *exec.Cmd, args []string) (string, error) {
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Available reports whether dir can grow task worktrees: git exists, dir is
// in a repository and that repository has a commit to branch from.
func Available(dir string) (repoRoot string, err error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("本机没有 git")
	}
	// One git process answers both questions in the usual case (the
	// workspace opening waits for it); a failure asks them one at a time
	// to tell which reason applies.
	if out, err := git(dir, "rev-parse", "--show-toplevel", "--verify", "HEAD"); err == nil {
		if i := strings.LastIndexByte(out, '\n'); i > 0 && isHex(out[i+1:]) {
			return strings.TrimSpace(out[:i]), nil
		}
	}
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New("不是 git 仓库")
	}
	if _, err := git(root, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", errors.New("仓库还没有提交")
	}
	return root, nil
}

func isHex(s string) bool {
	if len(s) < 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// together runs fns at once and returns when all are done: independent git
// calls overlap their process starts.
func together(fns ...func()) {
	var wg sync.WaitGroup
	for _, fn := range fns {
		wg.Go(fn)
	}
	wg.Wait()
}

// Rel is dir's path relative to repoRoot, in slash form; "." at the root.
func Rel(repoRoot, dir string) (string, error) {
	if r, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = r
	}
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	rel, err := filepath.Rel(repoRoot, dir)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("workspace is outside the repository root: %s", rel)
	}
	return filepath.ToSlash(rel), nil
}

// Create branches HEAD as branch in a new worktree named name under rootDir.
func Create(repoRoot, rootDir, name, branch string) (*Info, error) {
	return CreateAt(repoRoot, rootDir, name, branch, "HEAD")
}

// CreateAt branches the commit at as branch in a new worktree named name
// under rootDir.
func CreateAt(repoRoot, rootDir, name, branch, at string) (*Info, error) {
	return createAt(repoRoot, rootDir, name, branch, at, nil)
}

func createAt(repoRoot, rootDir, name, branch, at string, sparse []string) (*Info, error) {
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		return nil, err
	}
	var base string
	var err, exists error
	together(
		func() { base, err = git(repoRoot, "rev-parse", "--verify", "--end-of-options", at+"^{commit}") },
		func() { _, exists = git(repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch) },
	)
	if err != nil {
		return nil, err
	}
	if exists == nil {
		return nil, fmt.Errorf("分支已存在：%s", branch)
	}
	path := filepath.Join(rootDir, name)
	args := []string{"worktree", "add"}
	if len(sparse) > 0 {
		args = append(args, "--no-checkout")
	}
	if _, err := git(repoRoot, append(args, "-b", branch, path, base)...); err != nil {
		return nil, err
	}
	info := &Info{Name: name, Path: path, Branch: branch, Base: base}
	if len(sparse) > 0 {
		if err := checkoutSparse(repoRoot, info, sparse); err != nil {
			return nil, errors.Join(err, removeGit(repoRoot, info, true))
		}
	}
	if err := prepareDeps(repoRoot, info); err != nil {
		_ = removeGit(repoRoot, info, true)
		return nil, err
	}
	return info, nil
}

// RestoreMissing reattaches a previously granted checkout whose folder was
// removed by hand. Its branch may still contain commits. A discarded
// branch no longer exists and can be created from the new workspace HEAD.
func RestoreMissing(root string, info *Info) (bool, error) {
	ref := "refs/heads/" + info.Branch
	matches, err := git(root, "branch", "--list", "--format=%(refname)", info.Branch)
	if err != nil || matches != ref {
		return false, err
	}
	list, err := gitBytes(root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return false, err
	}
	for _, record := range strings.Split(string(list), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		if fields[0] == "worktree "+filepath.ToSlash(info.Path) && slices.Contains(fields, "branch "+ref) &&
			slices.ContainsFunc(fields, func(field string) bool { return strings.HasPrefix(field, "prunable ") }) {
			if _, err := git(root, "worktree", "remove", info.Path); err != nil {
				return false, err
			}
			break
		}
	}
	if _, err := git(root, "worktree", "add", info.Path, info.Branch); err != nil {
		return false, err
	}
	info.Links = nil
	info.PrivateCopies = nil
	if err := prepareDeps(root, info); err != nil {
		// Keep the original branch on rollback.
		_, cleanupErr := git(root, "worktree", "remove", "--force", info.Path)
		return false, errors.Join(err, cleanupErr)
	}
	return true, nil
}

func prepareDeps(root string, info *Info) error {
	if err := populateDeps(root, info); err != nil {
		return err
	}
	if len(info.Links) == 0 {
		return nil
	}
	common, err := commonDir(info.Path)
	if err != nil {
		return err
	}
	return writeExclude(common, info.Links)
}

func populateDeps(repoRoot string, info *Info) error {
	cmd := exec.Command("git", gitArgs([]string{"-C", repoRoot, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z"})...)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("listing ignored files: %w", err)
	}
	for _, ent := range bytes.Split(out, []byte{0}) {
		if len(ent) == 0 {
			continue
		}
		name := string(ent)
		isDir := strings.HasSuffix(name, "/")
		rel := strings.TrimSuffix(filepath.ToSlash(name), "/")
		base := filepath.Base(rel)
		if base != "node_modules" && base != ".venv" && base != "venv" && base != ".env" && !strings.HasPrefix(base, ".env.") {
			continue
		}
		if !safePath(repoRoot, rel) || !safePath(info.Path, rel) {
			continue
		}
		src := filepath.Join(repoRoot, filepath.FromSlash(rel))
		dst := filepath.Join(info.Path, filepath.FromSlash(rel))
		if isDir && (base == "node_modules" || base == ".venv" || base == "venv") {
			if st, err := os.Stat(filepath.Dir(dst)); err != nil || !st.IsDir() {
				continue
			}
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
			if err := linkDir(src, dst); err != nil {
				return err
			}
			info.Links = append(info.Links, rel)
			continue
		}
		if isDir || (base != ".env" && !strings.HasPrefix(base, ".env.")) {
			continue
		}
		if st, err := os.Stat(src); err != nil || st.Size() > 1<<20 {
			continue
		}
		if st, err := os.Stat(filepath.Dir(dst)); err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if _, err := git(info.Path, "check-ignore", "-q", "--", rel); err != nil {
			continue
		}
		info.PrivateCopies = append(info.PrivateCopies, rel)
		if err := copyFile(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func linkDir(src, dst string) error {
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", dst, src)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("mklink %s: %v: %s", dst, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return os.Symlink(src, dst)
}

func copyFile(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

var excludeMu sync.Mutex

func writeExclude(common string, links []string) error {
	excludeMu.Lock()
	defer excludeMu.Unlock()
	const begin = "# alcove worktree links (managed)"
	const end = "# end alcove"
	path := filepath.Join(common, "info", "exclude")
	if err := backupConfig(path); err != nil {
		return err
	}
	b, _ := os.ReadFile(path)
	text := string(b)
	// The block is shared by every alcove worktree of the repository:
	// keep the entries already managed for the others and union the new.
	seen := map[string]bool{}
	var entries []string
	for {
		i := strings.Index(text, begin)
		if i < 0 {
			break
		}
		body := ""
		j := strings.Index(text[i:], end)
		if j < 0 {
			text = text[:i]
		} else {
			body = text[i+len(begin) : i+j]
			j += i + len(end)
			if j < len(text) && text[j] == '\n' {
				j++
			}
			text = text[:i] + text[j:]
		}
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !seen[line] {
				seen[line] = true
				entries = append(entries, line)
			}
		}
	}
	for _, l := range links {
		l = "/" + filepath.ToSlash(strings.TrimSuffix(l, "/"))
		if !seen[l] {
			seen[l] = true
			entries = append(entries, l)
		}
	}
	var block strings.Builder
	block.WriteString(begin + "\n")
	for _, l := range entries {
		block.WriteString(l + "\n")
	}
	block.WriteString(end + "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += block.String()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// CommonDir is the repository's shared .git directory.
func CommonDir(dir string) (string, error) { return commonDir(dir) }

func commonDir(dir string) (string, error) {
	out, err := reviewGit(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Clean(out), nil
}

// Status reports whether the worktree has changes and how many commits its
// branch has beyond the repository's checked-out HEAD.
func Status(info *Info, repoRoot string) (dirty bool, unmerged int, err error) {
	var status, count string
	var statusErr, countErr error
	together(
		func() { status, statusErr = worktreeGit(info, repoRoot, "status", "--porcelain") },
		func() { count, countErr = git(repoRoot, "rev-list", "--count", "HEAD..refs/heads/"+info.Branch) },
	)
	if statusErr != nil {
		return false, 0, statusErr
	}
	dirty = status != ""
	if countErr != nil {
		return dirty, 0, countErr
	}
	fmt.Sscanf(count, "%d", &unmerged)
	return dirty, unmerged, nil
}

func commitEnvArgs(repoRoot string) []string {
	email, _ := reviewGit(repoRoot, "config", "user.email")
	if strings.TrimSpace(email) != "" {
		return nil
	}
	return []string{"-c", "user.name=Alcove", "-c", "user.email=alcove@localhost"}
}

// Merge commits the worktree's changes if needed and merges its branch into
// the repository's checked-out branch. config are options for git before its
// command, such as the project's own author.
func Merge(info *Info, repoRoot, title string, config ...string) error {
	unlock, err := beginReviewWrite(repoRoot)
	if err != nil {
		return err
	}
	defer unlock()
	if err := checkMergeSource(repoRoot, info); err != nil {
		return err
	}
	out, err := reviewGit(repoRoot, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if out != "" {
		return errors.New("工作区有未提交的改动，先提交或暂存后再合并")
	}
	// An executor that committed on a branch of its own: what is merged is
	// the task branch, which would not have its work.
	if _, err := takeBack(info, func(args ...string) (string, error) { return worktreeGit(info, repoRoot, args...) }); err != nil {
		return err
	}
	dirty, _, err := Status(info, repoRoot)
	if err != nil {
		return err
	}
	identity := slices.Clip(append(commitEnvArgs(repoRoot), config...))
	if dirty {
		// HEAD lives in the worktree's admin directory, which what ran
		// inside can rewrite: commit only onto the task's own branch.
		head, err := worktreeGit(info, repoRoot, "symbolic-ref", "-q", "HEAD")
		if err != nil || head != "refs/heads/"+info.Branch {
			return fmt.Errorf("worktree 的 HEAD 不在任务分支 %s 上（%s），不替它提交", info.Branch, firstLine(head))
		}
		if len(info.PrivateCopies) == 0 {
			if err := info.checkLocalFiles(repoRoot); err != nil {
				return err
			}
		}
		if err := info.checkPrivateCopies(repoRoot); err != nil {
			return err
		}
		if _, err := worktreeGit(info, repoRoot, "add", "-A"); err != nil {
			return err
		}
		if err := info.checkPrivateCopies(repoRoot); err != nil {
			return err
		}
		if _, err := worktreeGit(info, repoRoot, append(identity, "commit", "-m", "Alcove 任务："+title)...); err != nil {
			return &CommitError{Err: err}
		}
	}
	msg := "合并 Alcove 任务：" + title
	if _, err := reviewGit(repoRoot, append(identity, "merge", "--no-ff", "--no-edit", "-m", msg, "refs/heads/"+info.Branch)...); err != nil {
		state, inspectErr := InspectConflicts(repoRoot, nil)
		if inspectErr == nil && len(state.Files) > 0 {
			conflict := &ConflictError{}
			for _, file := range state.Files {
				conflict.Files = append(conflict.Files, file.Path)
			}
			return conflict
		}
		return err
	}
	return nil
}

// Remove deletes the worktree's dependency links, the worktree and its
// branch. Without force it refuses an unclean or unmerged worktree.
func Remove(info *Info, repoRoot string, force bool) error {
	if !force {
		dirty, unmerged, err := Status(info, repoRoot)
		if err != nil {
			return err
		}
		if dirty || unmerged != 0 {
			return errors.New("这个任务的 worktree 有未合并的改动")
		}
	}
	return removeGit(repoRoot, info, force)
}

func removeGit(repoRoot string, info *Info, force bool) error {
	if err := removeCheckout(repoRoot, info, force); err != nil {
		return err
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	if _, err := git(repoRoot, "branch", flag, info.Branch); err != nil {
		return err
	}
	return nil
}

// RemoveFiles deletes the worktree's dependency links, then its folder,
// for a workspace that is no longer a repository git could remove it from.
func RemoveFiles(info *Info) error {
	for _, rel := range info.Links {
		if err := unlinkDependency(info.Path, rel); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return retryWindows(func() error { return os.RemoveAll(info.Path) })
}

// retryWindows retries fn for a few seconds on Windows: handles of a
// process just stopped in the worktree can outlive it briefly, and Windows
// refuses to delete an open file or a process's working directory.
func retryWindows(fn func() error) error {
	err := fn()
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 25; i++ {
		time.Sleep(200 * time.Millisecond)
		err = fn()
	}
	return err
}

// Prune drops administrative entries of worktrees whose folder vanished.
func Prune(repoRoot string) {
	_, _ = git(repoRoot, "worktree", "prune")
}

// GitPaths are the git common-dir paths a commit inside a linked worktree
// writes (the spike's narrowest clean set), all canonical.
type GitPaths struct {
	Common string   // the shared .git directory
	Paths  []string // writable: Dirs then Files
	Dirs   []string // objects, [refs/heads/alcove, logs/refs/heads/alcove,] worktrees/<name>
	Files  []string // packed-refs.lock, [the task branch's ref and reflog files] (may not exist yet)
}

// GitWritable lists the git paths a commit inside the worktree at path
// writes, for bot sandboxes that confine writes per path: gitPaths and the
// refs/heads/alcove directories (a bind mount cannot grant a lock file that
// does not exist yet; executors get WritableForTask). common is the
// repository's shared .git directory from the host's own records (CommonDir
// of the main checkout); see trustedAdmin for why the worktree's own
// metadata is only checked, never followed. Every path must stay inside
// common once symlinks are resolved.
func GitWritable(path, common string) (GitPaths, error) {
	return gitPaths(path, common, filepath.Join("refs", "heads", "alcove"), filepath.Join("logs", "refs", "heads", "alcove"))
}

// gitPaths are objects, the given directories, worktrees/<name> and
// packed-refs.lock of the repository the worktree at path belongs to.
func gitPaths(path, common string, dirs ...string) (GitPaths, error) {
	common, name, err := trustedAdmin(path, common)
	if err != nil {
		return GitPaths{}, err
	}
	g := gitWritable(common, name, dirs)
	for _, p := range g.Paths {
		if !strings.HasPrefix(p, common+string(filepath.Separator)) {
			return GitPaths{}, fmt.Errorf("git 路径 %s 指到了仓库外面", p)
		}
	}
	return g, nil
}

// trustedAdmin checks that the worktree at path belongs to the repository
// whose shared .git directory is common and returns common (canonical) and
// the worktree's name under common/worktrees. What runs inside a worktree
// can rewrite its .git file and its admin directory, pointing git at a
// repository of its own whose config runs commands (core.fsmonitor,
// filters) or whose objects link elsewhere. So the .git file must name
// common/worktrees/<name>, and that directory's gitdir must point back at
// the worktree and its commondir at common.
func trustedAdmin(path, common string) (string, string, error) {
	common = canonical(common)
	path = canonical(path)
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "", "", err
	}
	line := strings.TrimSpace(string(b))
	const prefix = "gitdir: "
	if !strings.HasPrefix(line, prefix) {
		return "", "", errors.New("not a linked worktree")
	}
	admin := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(path, admin)
	}
	name := filepath.Base(filepath.Clean(admin))
	want := filepath.Join(common, "worktrees", name)
	if name == "." || name == ".." || canonical(admin) != want {
		return "", "", errors.New("worktree 的 .git 不指向这个仓库")
	}
	back, err := os.ReadFile(filepath.Join(want, "gitdir"))
	if err != nil || canonical(strings.TrimSpace(string(back))) != filepath.Join(path, ".git") {
		return "", "", errors.New("仓库里登记的 worktree 不是这一个")
	}
	cd, err := os.ReadFile(filepath.Join(want, "commondir"))
	c := strings.TrimSpace(string(cd))
	if err == nil && !filepath.IsAbs(c) {
		c = filepath.Join(want, c)
	}
	if err != nil || canonical(c) != common {
		return "", "", errors.New("worktree 的 commondir 不指向这个仓库")
	}
	// With extensions.worktreeConfig git reads config.worktree from the
	// admin directory, whose settings (core.fsmonitor, filters) would run
	// in the host's git. Allow only Git’s cone-mode sparse settings.
	if !safeSparseConfig(filepath.Join(want, "config.worktree")) {
		return "", "", errors.New("worktree 有自己的 config.worktree，不在宿主上跟随")
	}
	return common, name, nil
}

// worktreeGit runs git in the worktree with its git directories pinned to
// the repository's own (GIT_DIR, GIT_COMMON_DIR) after trustedAdmin checks
// them, so metadata rewritten from inside the worktree cannot lead the
// host's git to a repository whose config runs commands.
func worktreeGit(info *Info, repoRoot string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd, err := checkedGitCommand(ctx, info, repoRoot, args)
	if err != nil {
		return "", err
	}
	return reviewRun(ctx, cmd, args)
}

// checkedGitCommand builds worktreeGit's command without running it. The
// caller owns ctx and must keep it alive until the command has finished.
func checkedGitCommand(ctx context.Context, info *Info, repoRoot string, args []string) (*exec.Cmd, error) {
	common, err := commonDir(repoRoot)
	if err != nil {
		return nil, err
	}
	common, name, err := trustedAdmin(info.Path, common)
	if err != nil {
		return nil, fmt.Errorf("worktree %s 的 git 元数据被改过：%w", info.Path, err)
	}
	cmd := reviewCommand(ctx, args)
	cmd.Dir = info.Path
	cmd.Env = append(os.Environ(), "GIT_DIR="+filepath.Join(common, "worktrees", name), "GIT_COMMON_DIR="+common, "GIT_WORK_TREE="+canonical(info.Path))
	return cmd, nil
}

func gitWritable(common, name string, dirs []string) GitPaths {
	g := GitPaths{Common: common}
	paths := []string{filepath.Join(common, "objects")}
	for _, d := range dirs {
		paths = append(paths, filepath.Join(common, d))
	}
	for _, p := range append(paths, filepath.Join(common, "worktrees", name)) {
		g.Dirs = append(g.Dirs, canonical(p))
	}
	g.Files = []string{canonical(filepath.Join(common, "packed-refs.lock"))}
	g.Paths = append(append([]string(nil), g.Dirs...), g.Files...)
	return g
}

// canonical resolves symlinks; a path that does not exist yet resolves its
// parent instead (the lock file of a commit).
func canonical(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	dir, base := filepath.Split(path)
	if r, err := filepath.EvalSymlinks(strings.TrimSuffix(dir, string(filepath.Separator))); err == nil {
		return filepath.Join(r, base)
	}
	return path
}

// GitWorktreeName is the administrative name git gave the worktree at path.
func GitWorktreeName(path string) (string, error) {
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(b))
	const prefix = "gitdir: "
	if !strings.HasPrefix(line, prefix) {
		return "", errors.New("not a linked worktree")
	}
	return filepath.Base(strings.TrimSpace(strings.TrimPrefix(line, prefix))), nil
}

func firstLine(s string) string {
	if s == "" {
		return "分离或无效"
	}
	s, _, _ = strings.Cut(s, "\n")
	return s
}
