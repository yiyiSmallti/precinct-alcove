//go:build !windows

package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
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
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errHostRunning
	}
	return func() { f.Close() }, nil
}

// pairSignal delivers SIGUSR1, which asks a host without a window for a new
// pairing code.
func pairSignal() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	return ch
}
