//go:build android || (!darwin && !linux)

package sandbox

import (
	"errors"
	"os/exec"
)

func (Task) Command() (*exec.Cmd, error) { return nil, CheckTaskSandbox() }

// Android also satisfies the linux build tag, but runs only the mobile
// client. It cannot host the Linux bubblewrap sandbox.
func platformKind() string { return "none" }

// Windows has no bot sandbox in the first phase (ADR 0012 §5): it takes
// only executor work, which brings its own sandbox.
func newPlatform(Config) (platform, error) {
	return nil, errors.New("这台设备不支持 bot 沙盒（首期只有 macOS 和 Linux）")
}
