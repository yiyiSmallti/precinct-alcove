package development

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// PrepareSource accepts a release directory or a reproducibly packed
// source tree. Both must carry a detached signature, even on a dev build.
func PrepareSource(ctx context.Context, h *host.Host, source string, git bool) (*host.Plan, error) {
	tmp, err := os.MkdirTemp("", "alcove-source-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dir, origin := source, host.FolderSource+source
	if git {
		dir = filepath.Join(tmp, "repository")
		rev, e := checkout(ctx, source, dir)
		if e != nil {
			return nil, e
		}
		origin = host.GitSource + source + " @ " + rev
	} else if !filepath.IsAbs(dir) {
		return nil, errors.New("请使用本机文件夹绝对路径")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	archive := filepath.Join(tmp, "plugin.tgz")
	sigName := "alcove.sig"
	if _, e := root.Lstat("plugin.tgz"); e == nil {
		sigName = "plugin.tgz.sig"
		data, e := readRegular(root, "plugin.tgz", 128<<20)
		if e != nil {
			return nil, e
		}
		if e = os.WriteFile(archive, data, 0600); e != nil {
			return nil, e
		}
	} else {
		if _, e := Pack(dir, archive, pkg.Env{AlcoveVersion: h.AlcoveVersion, GOOS: h.GOOS}); e != nil {
			return nil, e
		}
	}
	sig, err := readRegular(root, sigName, 1024)
	if err != nil {
		return nil, fmt.Errorf("安装需要签名文件 %s：%w", sigName, err)
	}
	if err = os.WriteFile(archive+".sig", sig, 0600); err != nil {
		return nil, err
	}
	plan, err := h.Prepare(ctx, archive)
	if err != nil {
		return nil, err
	}
	if plan.SignedBy < 0 {
		h.Discard(plan)
		return nil, errors.New("插件签名无效")
	}
	plan.Source = origin
	return plan, nil
}

func validGitURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) < 2048 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && len(u.Path) > 1 && !strings.ContainsAny(raw, "\\\t\n\r #")
}

// Use only public HTTPS; no Git user configuration, credential helpers,
// local transports, checkout filters, hooks, templates or submodules.
func checkout(ctx context.Context, raw, dir string) (string, error) {
	if !validGitURL(raw) {
		return "", errors.New("请填写不含账号、令牌和查询参数的 HTTPS Git 地址")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	git, err := exec.LookPath("git")
	if err != nil {
		return "", errors.New("未找到 Git")
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, git, append([]string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false", "-c", "credential.helper=", "-c", "core.autocrlf=false", "-c", "core.hooksPath=" + filepath.Join(filepath.Dir(dir), "no-hooks")}, args...)...)
		cmd.Dir = filepath.Dir(dir)
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "GIT_LFS_SKIP_SMUDGE=1", "GIT_ATTR_NOSYSTEM=1"}
		for _, k := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "TMPDIR"} {
			if v := os.Getenv(k); v != "" {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		b, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("Git 获取失败，请检查地址、网络和公开访问权限：%w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	if _, err = run("clone", "--quiet", "--depth=1", "--no-local", "--no-recurse-submodules", "--template=", "--", raw, dir); err != nil {
		return "", err
	}
	return run("-C", dir, "rev-parse", "--verify", "HEAD")
}
