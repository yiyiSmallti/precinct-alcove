package shell

import tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"

// One writer per device/workspace path. Only the latest pending state matters,
// including a nil layout (return to the default view). Shell.mu protects the
// map, never disk access. The normal shutdown barrier waits for each writer.
type deskSave struct{ layout *tabs.Layout }

func (s *Shell) loadDesk(path string) (*tabs.Layout, error) {
	if pending := s.deskSaves[path]; pending != nil {
		return pending.layout.Clone(), nil
	}
	return tabs.Load(path)
}

func (s *Shell) saveDesk(path string, snapshot *tabs.Layout) {
	if s.deskSaves == nil {
		s.deskSaves = make(map[string]*deskSave)
	}
	running := s.deskSaves[path] != nil
	s.deskSaves[path] = &deskSave{snapshot}
	if running {
		return
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		for {
			s.mu.Lock()
			job := s.deskSaves[path]
			s.mu.Unlock()
			err := tabs.Save(path, job.layout)
			s.mu.Lock()
			done := s.deskSaves[path] == job
			if done {
				delete(s.deskSaves, path)
			}
			s.mu.Unlock()
			if done {
				if err != nil {
					s.post(func() { s.notice = tx("分屏布局未保存：") + describe(err) })
				}
				return
			}
		}
	}()
}
