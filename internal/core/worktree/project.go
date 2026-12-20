package worktree

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
	"go.yaml.in/yaml/v3"
)

// CreateProject reserves a new directory. Never reuse or erase an existing
// destination, even after a failed clone. Git supplies its own credentials.
func CreateProject(ctx context.Context, parent, name, source string) (string, error) {
	name = strings.TrimSpace(name)
	if !filepath.IsAbs(parent) || !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\:\r\n\x00") {
		return "", errors.New("请选择父目录并输入单个文件夹名称")
	}
	if source != "" && !filepath.IsAbs(source) {
		u, err := url.Parse(source)
		valid := err == nil && (u.Scheme == "https" || u.Scheme == "ssh") && u.Hostname() != "" && u.Path != "" && u.RawQuery == "" && u.Fragment == "" && (u.User == nil || u.Scheme == "ssh" && u.User.String() == u.User.Username())
		if !valid && !(strings.HasPrefix(source, "git@") && strings.Contains(source, ":") && !strings.Contains(source, "::") && !strings.ContainsAny(source, "?# \t\n\r")) {
			return "", errors.New("请输入无令牌的 HTTPS、SSH 仓库地址或本机绝对路径")
		}
	}
	dest := filepath.Join(parent, name)
	if err := os.Mkdir(dest, 0700); err != nil {
		return "", fmt.Errorf("无法新建目录，请确认目标不存在：%w", err)
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", gitArgs(args)...)
		cmd.Dir = dest
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file:https:ssh")
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("Git 操作失败，请检查仓库地址、访问权限及本机 Git 环境。目录已保留：%s（%w）", dest, err)
		}
		return nil
	}
	if source != "" {
		if err := run("clone", "--", source, "."); err != nil {
			return "", err
		}
	} else {
		if err := run("init", "-b", "main"); err != nil {
			return "", err
		}
		if err := run(append(commitEnvArgs(dest), "commit", "--allow-empty", "-m", "初始化项目")...); err != nil {
			return "", err
		}
	}
	return dest, nil
}

// Project is a snapshot. Execute only the parsed commands that were reviewed,
// never a second read from the new checkout (which can be from a pull request).
type Project struct {
	File, Preview, Digest string `yaml:"-"`
	Scripts               struct {
		Setup, Archive string
		Env            map[string]string
	}
	Env      map[string]string
	Worktree struct {
		Shared  []string `yaml:"sharedDirectories"`
		Include []string
	}
	ignored []string
}

func projectFile(root, name string) ([]byte, error) {
	const limit = 256 << 10
	path := filepath.Join(root, name)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s 必须是 256 KiB 以内的普通文件", name)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(b) > limit {
		return nil, fmt.Errorf("%s 超过 256 KiB", name)
	}
	return b, err
}

var envName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func ReadProject(root string) (*Project, error) {
	return ReadProjectAt(root, "")
}

// Use the selected commit's tracked configuration, falling back to the
// local repository for a private, untracked setup file.
func ReadProjectAt(root, commit string) (*Project, error) {
	read := func(name string) ([]byte, error) { return projectFile(root, name) }
	if commit != "" {
		if !isHex(commit) {
			return nil, errors.New("基线提交无效")
		}
		entries, err := git(root, "ls-tree", "-l", commit, "--", "alcove.yaml", "orca.yaml", ".worktreeinclude")
		if err != nil {
			return nil, err
		}
		files := map[string]string{}
		for _, line := range strings.Split(entries, "\n") {
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 5 || !strings.HasPrefix(fields[0], "100") || !isHex(fields[2]) {
				return nil, errors.New("基线中的项目配置必须是普通文件")
			}
			size, err := strconv.Atoi(fields[3])
			if err != nil || size > 256<<10 {
				return nil, errors.New("基线中的项目配置过大")
			}
			files[fields[4]] = fields[2]
		}
		read = func(name string) ([]byte, error) {
			if blob := files[name]; blob != "" {
				return gitBytes(root, "cat-file", "blob", blob)
			}
			if name != ".worktreeinclude" && (files["alcove.yaml"] != "" || files["orca.yaml"] != "") {
				return nil, nil
			}
			return projectFile(root, name)
		}
	}
	p := &Project{}
	for _, name := range []string{"alcove.yaml", "orca.yaml"} {
		raw, err := read(name)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			continue
		}
		if err := yaml.Unmarshal(raw, p); err != nil {
			return nil, fmt.Errorf("无法解析 %s：%w", name, err)
		}
		p.File = name
		p.Preview = name + "\n" + string(raw)
		break
	}
	for _, env := range []map[string]string{p.Env, p.Scripts.Env} {
		for k, v := range env {
			if !envName.MatchString(k) || strings.ContainsRune(v, 0) {
				return nil, errors.New("脚本环境变量无效")
			}
		}
	}
	if len(p.Worktree.Include) > 100 || len(p.Worktree.Shared) > 100 || len(p.Scripts.Setup) > 65536 || len(p.Scripts.Archive) > 65536 {
		return nil, errors.New("项目脚本或目录列表过长")
	}
	yamlSize := len(p.Preview)
	raw, err := read(".worktreeinclude")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "!") && !strings.ContainsAny(line, "*?") && len(p.ignored) < 1000 {
			p.ignored = append(p.ignored, line)
		}
	}
	if len(p.ignored) > 0 {
		p.Preview += "\n.worktreeinclude\n" + string(raw)
	}
	if p.Scripts.Setup == "" && p.Scripts.Archive == "" && len(p.Worktree.Shared)+len(p.Worktree.Include)+len(p.ignored) == 0 {
		return nil, nil
	}
	p.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(strconv.Itoa(yamlSize)+"\x00"+p.Preview)))
	return p, nil
}

func relativePath(s string) string {
	s = strings.TrimRight(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(s), "\\", "/"), "./"), "/")
	if !filepath.IsLocal(s) || strings.ContainsAny(s, ":\x00\n\r") {
		return ""
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(strings.TrimRight(part, " ."), ".git") {
			return ""
		}
	}
	return s
}

// Reject links at every level, including a symlink checked in as a parent
// directory in a different base commit. Missing destination components are OK.
func safePath(root, rel string) bool {
	if relativePath(rel) != rel || rel == "" {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		root = filepath.Join(root, part)
		st, err := os.Lstat(root)
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
	}
	return true
}

func unlinkDependency(root, rel string) error {
	parent := filepath.ToSlash(filepath.Dir(rel))
	if relativePath(rel) != rel || rel == "" || parent != "." && !safePath(root, parent) {
		return errors.New("共享目录路径已改变")
	}
	path := filepath.Join(root, rel)
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink == 0 {
		// Go 1.23+ reports Windows junctions as irregular. Readlink
		// recognizes junctions but rejects other reparse points.
		if runtime.GOOS != "windows" || st.Mode()&os.ModeIrregular == 0 {
			return errors.New("共享目录已被替换，保留本地文件")
		}
		if _, err := os.Readlink(path); err != nil {
			return errors.New("共享目录不是目录联接，保留本地文件")
		}
	}
	return os.Remove(path)
}

func (p *Project) Populate(root string, info *Info) error {
	before := len(info.Links)
	for _, entry := range p.Worktree.Shared {
		rel := relativePath(entry)
		if !safePath(root, rel) || !safePath(info.Path, rel) || strings.ContainsAny(rel, "*?[]%&|<>^!\"") {
			continue
		}
		src, dst := filepath.Join(root, rel), filepath.Join(info.Path, rel)
		if st, err := os.Lstat(src); err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			continue
		}
		if _, err := git(root, "check-ignore", "-q", "--", rel+"/"); err != nil {
			continue
		}
		if _, err := git(info.Path, "check-ignore", "-q", "--", rel+"/"); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := linkDir(src, dst); err != nil {
			return err
		}
		info.Links = append(info.Links, rel)
	}
	if len(info.Links) > before {
		common, err := CommonDir(root)
		if err != nil {
			return err
		}
		if err := writeExclude(common, info.Links[before:]); err != nil {
			return err
		}
	}
	// Git pathspecs cover literal files, directories and glob patterns.
	// Without exclude rules --others also lists ignored files.
	var total int64
	count := 0
	for _, group := range []struct {
		paths   []string
		ignored bool
	}{{p.Worktree.Include, false}, {p.ignored, true}} {
		args := []string{"ls-files", "--others", "-z"}
		if group.ignored {
			args = append(args, "--ignored", "--exclude-standard")
		}
		args = append(args, "--")
		for _, v := range group.paths {
			if rel := relativePath(v); rel != "" {
				if group.ignored {
					rel = ":(literal)" + rel
				}
				args = append(args, rel)
			}
		}
		if args[len(args)-1] == "--" {
			continue
		}
		b, err := gitBytes(root, args...)
		if err != nil {
			return err
		}
		var paths []string
		for _, rel := range strings.Split(string(b), "\x00") {
			if safePath(root, rel) && safePath(info.Path, rel) {
				paths = append(paths, rel)
			}
		}
		srcIgnored, err := ignoredPaths(root, paths)
		if err != nil {
			return err
		}
		dstIgnored, err := ignoredPaths(info.Path, paths)
		if err != nil {
			return err
		}
		for _, rel := range paths {
			private := group.ignored || srcIgnored[rel] || envFile(rel)
			if private && !dstIgnored[rel] {
				continue
			}
			src, dst := filepath.Join(root, rel), filepath.Join(info.Path, rel)
			st, err := os.Lstat(src)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			if _, err := os.Lstat(dst); !os.IsNotExist(err) {
				continue
			}
			if private {
				info.PrivateCopies = append(info.PrivateCopies, rel)
			}
			total += st.Size()
			count++
			if total > 2<<30 || count > 50000 {
				return errors.New("项目复制超出 2 GiB 或 50000 个文件")
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			if err := copyFile(src, dst); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Project) Run(root string, info *Info, archive bool) error {
	return p.RunContext(context.Background(), root, info, archive)
}

func (p *Project) RunContext(parent context.Context, root string, info *Info, archive bool) error {
	script, label := p.Scripts.Setup, "初始化"
	if archive {
		script, label = p.Scripts.Archive, "归档"
	}
	if strings.TrimSpace(script) == "" {
		return nil
	}
	common, err := CommonDir(root)
	if err != nil {
		return err
	}
	if _, _, err := trustedAdmin(info.Path, common); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(strings.TrimSpace(script), "#!") {
			return errors.New("Windows 项目脚本请使用 cmd 语法")
		}
		// Passing a multi-line string to cmd /c executes only its first line.
		file, err := os.CreateTemp("", "alcove-hook-*.cmd")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		body := "@echo off\r\nsetlocal DisableDelayedExpansion\r\n" + strings.ReplaceAll(strings.ReplaceAll(script, "\r\n", "\n"), "\n", "\r\n") + "\r\n"
		_, writeErr := file.WriteString(body)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return err
		}
		cmd = exec.CommandContext(ctx, "cmd.exe", "/D", "/C", file.Name())
	} else {
		cmd = exec.CommandContext(ctx, "/bin/bash", "-ec", script)
		if strings.HasPrefix(script, "#!") {
			first, _, _ := strings.Cut(script, "\n")
			if argv := strings.Fields(first[2:]); len(argv) > 0 {
				cmd = exec.CommandContext(ctx, argv[0], append(argv[1:], "-es")...)
				cmd.Stdin = strings.NewReader(script)
			}
		}
	}
	cmd.Dir = info.Path
	cmd.Env = os.Environ()
	for _, env := range []map[string]string{p.Env, p.Scripts.Env} {
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	for _, prefix := range []string{"ORCA_", "ALCOVE_"} {
		cmd.Env = append(cmd.Env, prefix+"ROOT_PATH="+root, prefix+"WORKTREE_PATH="+info.Path, prefix+"WORKSPACE_NAME="+info.Name, prefix+"WORKTREE_ID="+info.Name, prefix+"WORKSPACE_ID="+info.Name)
	}
	cmd.Env = append(cmd.Env, "CONDUCTOR_ROOT_PATH="+root, "CONDUCTOR_WORKSPACE_PATH="+info.Path, "CONDUCTOR_WORKSPACE_NAME="+info.Name, "GHOSTX_ROOT_PATH="+root, "ALCOVE_BRANCH="+info.Branch, "ALCOVE_BASE="+info.Base)
	proctree.OwnProcessGroup(cmd)
	contained := make(chan struct{})
	cmd.Cancel = func() error {
		<-contained
		return proctree.KillTree(cmd)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s脚本启动失败：%w", label, err)
	}
	proctree.Contain(cmd)
	defer proctree.Release(cmd)
	close(contained)
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%s脚本失败（%s）：%w", label, info.Path, err)
	}
	return nil
}

// ArchiveHead reads the actual checkout, not the original base saved on the
// task. Validate its admin directory before invoking git on writable metadata.
func ArchiveHead(root string, info *Info) (string, error) {
	head, err := worktreeGit(info, root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	if !isHex(head) {
		return "", errors.New("副本提交无效")
	}
	return head, nil
}
