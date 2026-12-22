package tasks

import (
	"errors"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Ref is workspace-qualified since a session id need not be globally unique.
type Ref struct {
	Workspace string `json:"workspace"`
	ID        string `json:"id"`
}

type Placement struct {
	Parent   Ref       `json:"parent,omitzero"`
	Status   string    `json:"status,omitempty"`
	Sleeping bool      `json:"sleeping,omitempty"`
	Visited  time.Time `json:"visited,omitzero"`
	// Hibernated is when the task was put to sleep for being idle (its
	// program or runtime stopped, to resume when it is opened); zero while
	// it is awake. Unlike Sleeping it stays in the lists.
	Hibernated time.Time `json:"hibernated,omitzero"`
	// KeepAwake keeps the task from automatic hibernation.
	KeepAwake bool `json:"keepAwake,omitempty"`
}

func (f *file) lookup(ref Ref) *Task {
	for i, t := range f.Workspaces[ref.Workspace] {
		if t.ID == ref.ID {
			return &f.Workspaces[ref.Workspace][i]
		}
	}
	return nil
}

func detachChildren(f *file, parent Ref) {
	for _, list := range f.Workspaces {
		for i, t := range list {
			p := t.Placement.Parent
			if p == parent || parent.ID == "" && parent.Workspace == p.Workspace {
				list[i].Placement.Parent = Ref{}
			}
		}
	}
}

// Place validates the entire ancestry under the same lock as the write.
// Ordinary runtime saves must never revert a newer manual decision.
func (s *Store) Place(ref Ref, next Placement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	t := f.lookup(ref)
	if t == nil {
		return errors.New("任务不存在")
	}
	seen := map[Ref]bool{ref: true}
	for cur := next.Parent; cur != (Ref{}); {
		if seen[cur] {
			return errors.New("不能将任务自身或其子任务设为父任务")
		}
		seen[cur] = true
		parent := f.lookup(cur)
		if parent == nil {
			return errors.New("父任务不存在")
		}
		cur = parent.Placement.Parent
	}
	if t.Placement.Visited.After(next.Visited) {
		next.Visited = t.Placement.Visited
	}
	t.Placement = next
	return fsutil.WriteJSON(s.Path, f, 0600)
}

// SpaceIndex takes a single snapshot, including shared references in other
// projects. load decodes new values and no entry aliases the live UI.
func (s *Store) SpaceIndex() (map[string][]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	return f.Workspaces, err
}
