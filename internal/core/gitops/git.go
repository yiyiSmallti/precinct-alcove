// Package gitops provides local source control through the installed Git CLI.
// Load a snapshot off the UI thread, present its selections, then call Execute
// on that same snapshot. Reload even on error (a pull may have left conflicts).
package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

var credentials = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s]+@`)

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), b.limit-b.buf.Len())
	b.overflow = b.overflow || n < len(p)
	b.buf.Write(p[:n])
	return len(p), nil
}

func (s *Snapshot) run(ctx context.Context, input string, args ...string) (string, error) {
	if err := s.validate(); err != nil {
		return "", err
	}
	dir := s.Root
	if !filepath.IsAbs(dir) {
		return "", errors.New("需要仓库的绝对路径")
	}
	var overrides []string
	if s.linked {
		var err error
		if overrides, err = s.childConfig(ctx, args); err != nil {
			return "", err
		}
	}
	opts := []string{"--no-optional-locks", "-c", "color.ui=false", "-c", "submodule.recurse=false"}
	if s.linked {
		opts = append(opts, "-c", "diff.ignoreSubmodules=dirty", "-c", "diff.submodule=short")
		if s.hooks != "" {
			opts = append(opts, "-c", "core.hooksPath="+s.hooks)
		}
	}
	opts = append(opts, s.Config...)
	// Stash calls clean with its own magic pathspec. Restrict literal
	// parsing to commands that actually receive user paths.
	switch args[0] {
	case "restore", "diff", "status":
		opts = append(opts, "--literal-pathspecs")
	}
	if runtime.GOOS == "windows" {
		opts = append(opts, "-c", "core.longpaths=true")
	}
	cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
	hideConsole(cmd)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	for _, entry := range cmd.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(k) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_EDITOR=true", "GIT_MERGE_AUTOEDIT=no")
	if s.linked {
		cmd.Env = append(cmd.Env, "GIT_DIR="+s.gitDir, "GIT_COMMON_DIR="+s.common, "GIT_WORK_TREE="+s.Root)
		cmd.Env = append(cmd.Env, overrides...)
	}
	cmd.Stdin = strings.NewReader(input)
	out, diag := limitedBuffer{limit: 32 << 20}, limitedBuffer{limit: 32 << 10}
	cmd.Stdout, cmd.Stderr = &out, &diag
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(diag.buf.String())
		if msg == "" {
			msg = strings.TrimSpace(out.buf.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		msg = credentials.ReplaceAllString(msg, "${1}***@")
		return "", fmt.Errorf("Git %s 失败：%s", args[0], msg[:min(len(msg), 4096)])
	}
	if out.overflow {
		return "", errors.New("Git 输出过大，无法安全显示")
	}
	if strings.Contains(diag.buf.String(), "Applying autostash resulted in conflicts") {
		return "", errors.New("自动恢复改动时发生冲突，已保留在储藏列表中")
	}
	return out.buf.String(), nil
}

// Git changes the local branch section when publishing, tracking, renaming
// or deleting. Keep a private copy first, including fields unknown to us.
func (s *Snapshot) backupConfig() error {
	path := filepath.Join(s.common, "config")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path+".alcove-backup", data, 0600)
}
