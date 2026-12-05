//go:build !windows

package hostipc

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

func umask(mask int) int { return syscall.Umask(mask) }

// listen opens a Unix socket at name (an absolute path, or a file name placed
// in the temp directory) with mode 0600. A stale socket file is replaced.
func listen(name string) (net.Listener, string, error) {
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(os.TempDir(), name+".sock")
	}
	// macOS caps sun_path at 104 bytes (Linux at 108); fail clearly instead
	// of binding a truncated path.
	if len(path) > 103 {
		return nil, "", fmt.Errorf("socket path too long (%d bytes, max 103): %s", len(path), path)
	}
	os.Remove(path)
	old := umask(0o177)
	ln, err := net.Listen("unix", path)
	umask(old)
	if err != nil {
		return nil, "", err
	}
	// Another listener on the same name (an Alcove restarted in the same process, or a quick restart) may still be
	// closing; Go's default unlink-on-close would then delete this socket. Remove the file on Close only while it is
	// still ours.
	ul := ln.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	info, err := os.Stat(path)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		ul.Close()
		return nil, "", err
	}
	return &ownedListener{UnixListener: ul, path: path, info: info}, path, nil
}

type ownedListener struct {
	*net.UnixListener
	path string
	info os.FileInfo
}

func (l *ownedListener) Close() error {
	err := l.UnixListener.Close()
	if cur, statErr := os.Stat(l.path); statErr == nil && os.SameFile(cur, l.info) {
		os.Remove(l.path)
	}
	return err
}
