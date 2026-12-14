package tasks

import "errors"

// GTDStatus is the user's plan for a conversation, independent of execution.
type GTDStatus string

const (
	GTDAuto    GTDStatus = ""
	GTDNext    GTDStatus = "next"
	GTDWaiting GTDStatus = "waiting"
	GTDLater   GTDStatus = "later"
	GTDDone    GTDStatus = "done"
)

func (s *Store) SetGTD(ws, id string, status GTDStatus) error {
	switch status {
	case GTDAuto, GTDNext, GTDWaiting, GTDLater, GTDDone:
	default:
		return errors.New("未知 GTD 状态")
	}
	found := false
	err := s.edit(func(f *file) {
		for i, t := range f.Workspaces[ws] {
			if t.ID == id {
				f.Workspaces[ws][i].GTD = status
				found = true
				return
			}
		}
	})
	if err == nil && !found {
		return errors.New("会话不存在")
	}
	return err
}
