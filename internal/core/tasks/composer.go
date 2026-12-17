package tasks

import (
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Composer data belongs to this device. Never include it in transcripts,
// workspace exports, runtime prompts or the phone's task index.
type Composer struct {
	Preview      string           `json:"preview,omitempty"`
	PreviewFiles []string         `json:"previewFiles,omitempty"`
	Draft        string           `json:"draft,omitempty"`
	Files        []string         `json:"files,omitempty"`
	Queue        []PendingMessage `json:"queue,omitempty"`
}

type PendingMessage struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Empty reports whether nothing waits to be sent.
func (d Composer) Empty() bool {
	return d.Draft == "" && d.Preview == "" && len(d.PreviewFiles) == 0 && len(d.Files) == 0 && len(d.Queue) == 0
}

func (s *Store) composerPath(ws, id string) string {
	return filepath.Join(s.Dir, safe(ws), "composer", safe(id)+".json")
}

func (s *Store) LoadComposer(ws, id string) (d Composer, err error) {
	if s.Dir != "" {
		err = fsutil.ReadJSON(s.composerPath(ws, id), &d)
	}
	return
}

func (s *Store) SaveComposer(ws, id string, d Composer) error {
	if s.Dir == "" {
		return nil
	}
	p := s.composerPath(ws, id)
	if d.Empty() {
		if err := os.Remove(p); !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return fsutil.WriteJSON(p, d, 0600)
}
