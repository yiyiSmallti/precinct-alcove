//go:build !darwin && !windows

package computeruse

import (
	"context"
	"errors"
	"os/exec"
)

func command(context.Context, []byte) (*exec.Cmd, error) {
	return nil, errors.New("电脑操作仅支持 macOS 和 Windows")
}
