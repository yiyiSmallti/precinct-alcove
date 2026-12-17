//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"runtime"
)

func systemFocusSilences() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	home, err := os.UserHomeDir()
	return err == nil && macFocusSilences(filepath.Join(home, "Library", "DoNotDisturb", "DB"), notificationBundleID)
}
