package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lockHost takes the data directory's host lock (<data>/host/host.lock),
// held while this process lives; another Alcove holding it is
// errHostRunning.
func lockHost(data string) (func(), error) {
	dir := filepath.Join(data, "host")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		f.Close()
		return nil, errHostRunning
	}
	return func() { f.Close() }, nil
}

// pairSignal has no signal to wait for on Windows: the code at start, then
// restart for another.
func pairSignal() <-chan os.Signal { return nil }
