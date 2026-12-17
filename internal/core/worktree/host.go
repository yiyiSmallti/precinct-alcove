package worktree

import (
	"fmt"
	"path/filepath"
)

// HostGitDirs validates a linked checkout against the host repository. Before
// each Git invocation pin GIT_DIR and GIT_COMMON_DIR to the returned paths and
// GIT_WORK_TREE to path. Never discover common from the task's own checkout.
func HostGitDirs(path, common string) (admin, shared string, err error) {
	shared, name, err := trustedAdmin(path, common)
	if err != nil {
		return "", "", fmt.Errorf("worktree %s 的 git 元数据被改过：%w", path, err)
	}
	return filepath.Join(shared, "worktrees", name), shared, nil
}
