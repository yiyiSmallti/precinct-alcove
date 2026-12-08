//go:build !darwin && !linux

package sandbox

import "errors"

func platformKind() string { return "none" }

// Windows has no bot sandbox in the first phase (ADR 0012 §5): it takes
// only executor work, which brings its own sandbox.
func newPlatform(Config) (platform, error) {
	return nil, errors.New("这台设备不支持 bot 沙盒（首期只有 macOS 和 Linux）")
}
