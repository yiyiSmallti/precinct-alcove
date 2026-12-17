package computeruse

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	return cmd, nil
}
