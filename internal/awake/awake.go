// Package awake keeps the computer from sleeping while Alcove has tasks
// running (ADR 0017 决定 6), when the user asked for it: an idle-sleep
// assertion through caffeinate on macOS, SetThreadExecutionState on
// Windows, nothing elsewhere. A closed lid still sleeps.
package awake

import "sync"

// Keeper holds the assertion while held; the zero value is ready.
type Keeper struct {
	mu   sync.Mutex
	held release
}

// release ends one hold.
type release func()

// Set holds the assertion when on and releases it when off; repeating the
// current state does nothing.
func (k *Keeper) Set(on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case on && k.held == nil:
		k.held = hold()
	case !on && k.held != nil:
		k.held()
		k.held = nil
	}
}

// Held reports whether the assertion is held.
func (k *Keeper) Held() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.held != nil
}
