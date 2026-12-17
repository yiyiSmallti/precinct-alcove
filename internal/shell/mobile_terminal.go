package shell

import (
	"errors"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// RemoteStartShell handles a paired controller when this window owns the PTY.
func (s *Shell) RemoteStartShell(wsID string) (string, error) {
	var id string
	s.now(func() {
		if !s.isRemote() {
			if v := s.views[wsID]; v != nil {
				if tk := s.newTerminal(v, termsess.Shell, false, ""); tk != nil {
					id = tk.meta.ID
				}
			}
		}
	})
	if id == "" {
		return "", errors.New("无法在这个项目新开终端")
	}
	return id, nil
}
