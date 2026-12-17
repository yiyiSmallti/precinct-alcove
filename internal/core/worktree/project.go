package worktree

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
