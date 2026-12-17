package computeruse

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func command(ctx context.Context, data []byte) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(exe), "..", "Resources", "runtime", "alcove-computer-helper")
	if _, err = os.Stat(path); err != nil {
		return nil, errors.New("未找到电脑操作助手，请安装包含此组件的 Alcove 桌面版")
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = bytes.NewReader(data)
	stopGracefully(cmd)
	return cmd, nil
}

// The helper may be holding the mouse button in the target application.
// Let it send mouse-up and return the key window before it is killed.
func stopGracefully(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
}
