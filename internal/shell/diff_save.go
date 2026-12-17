package shell

import (
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Only the last snapshot waiting behind the active disk write is needed.
// The short lock never covers the filesystem, including backup and sync.
type diffPrefWrites struct {
	mu      sync.Mutex
	pending *diffPrefs
	// shown is what was last read or saved, for the settings page.
	shown *diffPrefs
}

func (q *diffPrefWrites) read(name string, dst *diffPrefs) error {
	q.mu.Lock()
	p := q.pending
	q.mu.Unlock()
	if p != nil {
		*dst = *p
		return nil
	}
	err := fsutil.ReadJSON(name, dst)
	p = new(diffPrefs)
	*p = *dst
	q.mu.Lock()
	q.shown = p
	q.mu.Unlock()
	return err
}

// diffPrefsShown are the viewer's options for the settings page, which draws
// them every frame: the file is read once.
func (s *Shell) diffPrefsShown() diffPrefs {
	q := &s.diffSave
	q.mu.Lock()
	p := q.shown
	q.mu.Unlock()
	if p != nil {
		return *p
	}
	var out diffPrefs
	_ = q.read(s.diffPrefsPath(), &out)
	return out
}

// setDiffPrefs is a change made on the settings page: an open viewer follows.
func (s *Shell) setDiffPrefs(p diffPrefs) {
	if s.diff != nil && s.diff.browser != nil {
		v := s.diff.browser
		prev := v.prefs
		v.prefs = p
		v.prefsChanged(prev)
	}
	s.saveDiffPrefs(p)
}

func (s *Shell) saveDiffPrefs(p diffPrefs) {
	name := s.diffPrefsPath()
	q := &s.diffSave
	q.mu.Lock()
	busy := q.pending != nil
	q.pending, q.shown = &p, &p
	q.mu.Unlock()
	if busy {
		return
	}
	s.saves.pending.Go(func() {
		err := q.flush(name, writeDiffPrefs)
		if err != nil {
			s.post(func() {
				if s.diff != nil && s.diff.browser != nil {
					s.diff.browser.prefErr = tx("无法保存显示偏好：") + err.Error()
					return
				}
				s.notice = tx("无法保存改动对比的设置：") + describe(err)
			})
		}
	})
}

func (q *diffPrefWrites) flush(name string, write func(string, diffPrefs) error) error {
	for {
		q.mu.Lock()
		p := q.pending
		q.mu.Unlock()
		err := write(name, *p)
		q.mu.Lock()
		if q.pending == p {
			q.pending = nil
			q.mu.Unlock()
			return err
		}
		q.mu.Unlock()
	}
}
