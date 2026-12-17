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
}

func (q *diffPrefWrites) read(name string, dst *diffPrefs) error {
	q.mu.Lock()
	p := q.pending
	q.mu.Unlock()
	if p != nil {
		*dst = *p
		return nil
	}
	return fsutil.ReadJSON(name, dst)
}

func (s *Shell) saveDiffPrefs(v *diffBrowser) {
	name, p := s.diffPrefsPath(), v.prefs
	q := &s.diffSave
	q.mu.Lock()
	busy := q.pending != nil
	q.pending = &p
	q.mu.Unlock()
	if busy {
		return
	}
	s.saves.pending.Go(func() {
		err := q.flush(name, writeDiffPrefs)
		if err != nil {
			s.post(func() {
				if s.diff != nil && s.diff.browser != nil {
					s.diff.browser.prefErr = "无法保存显示偏好：" + err.Error()
				}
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
