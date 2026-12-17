package lsp

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxWatched = 20000
	scanTime   = 3 * time.Second
	// scanEvery is the pause between two looks at the files on disk.
	scanEvery = 3 * time.Second
)

type fileStamp struct {
	size int64
	mod  time.Time
}

type fileEvent struct {
	URI  string `json:"uri"`
	Type int    `json:"type"` // 1 created, 2 changed, 3 deleted
}

var unwatched = map[string]bool{"node_modules": true, "target": true, "venv": true, "__pycache__": true, "Pods": true}

// scan reads the stamps of the project's files the server knows about. It is
// nil when there are too many to tell what changed.
func (s *Server) scan(ctx context.Context, root string) map[string]fileStamp {
	ctx, cancel := context.WithTimeout(ctx, scanTime)
	defer cancel()
	out := map[string]fileStamp{}
	whole := true
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || len(out) >= maxWatched {
			whole = false
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (unwatched[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !s.Handles(path) && !slices.Contains(s.manifests, d.Name()) {
			return nil
		}
		if info, err := d.Info(); err == nil {
			out[path] = fileStamp{info.Size(), info.ModTime()}
		}
		return nil
	})
	if !whole {
		return nil
	}
	return out
}

// changes is what happened to the files between two scans.
func changes(old, now map[string]fileStamp) []fileEvent {
	if old == nil || now == nil {
		return nil
	}
	var out []fileEvent
	for path, st := range now {
		was, ok := old[path]
		switch {
		case !ok:
			out = append(out, fileEvent{pathURI(path), 1})
		case was.size != st.size || !was.mod.Equal(st.mod):
			out = append(out, fileEvent{pathURI(path), 2})
		}
	}
	for path := range old {
		if _, ok := now[path]; !ok {
			out = append(out, fileEvent{pathURI(path), 3})
		}
	}
	return out
}
