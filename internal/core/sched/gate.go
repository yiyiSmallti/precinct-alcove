package sched

import "os"

// Load is how much work a device has: running now (parked work holds no
// place) and waiting for one there. An empty device counts everything.
func (s *Scheduler) Load(device string) (running, queued int) {
	s.view.RLock()
	defer s.view.RUnlock()
	for id := range s.active {
		t := s.tasks[id]
		if device != "" && t.Device != device && (t.Want == nil || t.Want.Device != device) {
			continue
		}
		switch {
		case t.Gate || t.Record:
		case t.State == Queued || t.Want != nil:
			queued++
		case t.Parked.IsZero():
			running++
		}
	}
	return running, queued
}

// LockFile keeps path.lock for this process until the file is closed, as
// Open does for a journal.
func LockFile(path string) (*os.File, error) { return lockPath(path) }
