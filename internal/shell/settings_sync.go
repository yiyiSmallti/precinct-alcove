package shell

import "github.com/yiyiSmallti/precinct-alcove/internal/app"

// editLocalSettings changes this device's settings with a fresh read inside
// the same lock notification preference saves use, so a snapshot read before
// another change cannot write that change back to an older value.
func (s *Shell) editLocalSettings(edit func(*app.Settings)) error {
	s.settingsSave.Lock()
	defer s.settingsSave.Unlock()
	st, err := s.App.Settings()
	if err != nil {
		return err
	}
	edit(&st)
	return s.App.SaveSettings(st)
}
