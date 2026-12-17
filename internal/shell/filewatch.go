package shell

import (
	"context"
	"path"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// Keeping the tree right while it shows: its folder is watched, and what Git
// says is read again after changes and now and then, as a commit changes
// nothing that is watched. Nothing runs while no tree is on screen.

const (
	gitEvery  = 2 * time.Second  // at most this often, as files change
	gitPoll   = 15 * time.Second // and without any change
	pollFiles = 5 * time.Second  // where a folder cannot be watched
)

// dirWatch is the watch on the folder the tree shows.
type dirWatch struct {
	dir  string
	stop context.CancelFunc
}

// gitState is what Git says of the files in dir.
type gitState struct {
	dir     string
	files   *fileops.GitStatusMap
	reading bool
	again   bool // something changed while it was read, or too soon after
	at      time.Time
}

func (g *gitState) of(dir, path string, folder bool) fileops.GitFileStatus {
	if g.dir != dir {
		return fileops.GitNone
	}
	return g.files.StatusOf(path, folder)
}

// WatchDir is Shell.WatchDir through the system's file events.
func WatchDir(ctx context.Context, dir string, changed func(dirs []string)) error {
	w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: true, HintsOnly: true, Debounce: 200 * time.Millisecond, MaxDelay: 2 * time.Second,
		Ignore: func(p string, _ bool) bool {
			switch path.Base(p) {
			case ".git", "node_modules":
				return true
			}
			return false
		},
	})
	if err != nil {
		return err
	}
	defer w.Close()
	for {
		events, err := w.Next(ctx)
		if err != nil {
			return err
		}
		dirs := make([]string, 0, len(events))
		for _, e := range events {
			dirs = append(dirs, filepath.Join(dir, filepath.FromSlash(e.Path)))
		}
		changed(dirs)
	}
}

// watchFiles watches dir, which the tree shows, instead of what it watched.
func (s *Shell) watchFiles(dir string) {
	f := &s.files
	if f.closed || f.watch != nil && f.watch.dir == dir {
		return
	}
	s.unwatchFiles()
	ctx, stop := context.WithCancel(context.Background())
	w := &dirWatch{dir: dir, stop: stop}
	f.watch = w
	// What was read of it earlier may be old by now.
	s.staleFiles(dir)
	on := func(fn func()) {
		s.post(func() {
			if f.watch == w {
				fn()
			}
		})
	}
	watch, active := s.WatchDir, s.Active
	if watch == nil {
		return
	}
	go func() {
		err := watch(ctx, dir, func(dirs []string) { on(func() { s.filesChanged(dir, dirs) }) })
		if err == nil || ctx.Err() != nil {
			return
		}
		// A network disk, or too much to watch: look now and then instead.
		every(ctx, pollFiles, func() {
			on(func() {
				if active == nil || active() {
					s.filesChanged(dir, []string{dir})
				}
			})
		})
	}()
	go every(ctx, gitPoll, func() {
		on(func() {
			if active == nil || active() {
				s.readGit(dir)
			}
		})
	})
}

func every(ctx context.Context, d time.Duration, f func()) {
	tick := time.NewTicker(d)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			f()
		}
	}
}

func (s *Shell) unwatchFiles() {
	if w := s.files.watch; w != nil {
		s.files.watch = nil
		w.stop()
	}
}

// filesChanged reads the folders again that something changed in or under.
func (s *Shell) filesChanged(root string, dirs []string) {
	for _, d := range dirs {
		if d == root {
			s.staleFiles(root)
			return
		}
	}
	for p, l := range s.panels.dirs {
		for _, d := range dirs {
			// A folder made or removed shows in the one around it.
			if pathWithin(p, d) || p == filepath.Dir(d) {
				l.stale = true
				break
			}
		}
	}
	s.filesStale(root)
}

// filesStale is called when folders read under dir are to be read again.
func (s *Shell) filesStale(dir string) {
	f := &s.files
	f.tree.gen++
	if w := f.watch; w != nil && (pathWithin(dir, w.dir) || pathWithin(w.dir, dir)) {
		s.readGit(w.dir)
	}
}

// readGit reads what Git says of dir in the background, at most once at a
// time and not too often.
func (s *Shell) readGit(dir string) {
	g := &s.files.git
	if s.files.closed {
		return
	}
	if g.dir != dir {
		*g = gitState{dir: dir}
	}
	if g.reading {
		g.again = true
		return
	}
	g.reading, g.again = true, false
	wait := max(0, gitEvery-time.Since(g.at))
	go func() {
		time.Sleep(wait)
		m, err := fileops.ReadGitStatus(context.Background(), dir)
		s.post(func() {
			if g.dir != dir || !g.reading {
				return // another folder is shown by now
			}
			g.reading, g.at = false, time.Now()
			if err == nil {
				g.files = m
			}
			if g.again && s.files.watch != nil && s.files.watch.dir == dir {
				s.readGit(dir)
			}
		})
	}()
}

// CloseFiles stops what the files' view runs and drops what it kept to undo.
// Main calls it as the app quits.
func (s *Shell) CloseFiles() {
	s.mu.Lock()
	f := &s.files
	f.closed = true
	s.unwatchFiles()
	s.stopSearch()
	s.stopQuick()
	history := f.history
	f.history = nil
	s.mu.Unlock()
	for _, fc := range history {
		if fc.ch.Forget != nil {
			fc.ch.Forget()
		}
	}
}

// settleFiles stops watching once a frame went by without the tree.
func (s *Shell) settleFiles(c *ui.Context) {
	if !s.files.drawn {
		s.unwatchFiles()
		s.stopSearch()
	}
	if s.files.side != s.files.sideOn {
		s.files.sideOn = s.files.side
		c.AnimationFrame() // a split's tree changes with it
	}
	s.files.drawn, s.files.side = false, false
}

// openAt opens a file of the workspace in the column, at a line from 1 unless
// it is 0: in the tab it has already, or a new one.
func (s *Shell) openAt(v *wsView, path string, line int) {
	if fp := s.previewOf(v); fp != nil && fp.edit != nil && fp.edit.web != nil && fp.path != path {
		s.flushWebEdit(fp, func() {
			if s.previewOf(v) != fp || fp.edit == nil || fp.edit.closed {
				return
			}
			s.openAtReady(v, path, line)
		})
		return
	}
	s.openAtReady(v, path, line)
}

func (s *Shell) openAtReady(v *wsView, path string, line int) {
	if fp := s.previewOf(v); fp != nil && fp.edit != nil && fp.edit.web != nil && fp.edit.dirty() &&
		s.ownSettings().Editor.AutoSave && !fp.edit.conflict {
		s.saveFile(v, fp, saveAsk{auto: true})
	}
	if !s.askUnsaved(v, path, line) {
		s.showAt(v, path, line)
	}
}

// showAt is openAt whatever is unsaved in the tab in front.
func (s *Shell) showAt(v *wsView, path string, line int) {
	s.noteRecent(v.ws.ID, path)
	if s.switchToFile(v, path) {
		fp := s.previewOf(v)
		if line <= 0 || fp == nil {
			return
		}
		fp.line, fp.col = line, 0
		if fp.edit != nil {
			fp.edit.goTo(line)
		} else if !fp.plugin && !fp.starting {
			if u := s.previewURL(fp, line); u != "" {
				fp.url = u // loaded as the preview is drawn
			}
		}
		return
	}
	s.openPathAt(v.ws.ID, path, line)
}

// previewURL is the address of a file's built-in preview, "" before the first
// file was previewed.
func (s *Shell) previewURL(fp *filePreviewState, line int) string {
	s.previewSrvMu.Lock()
	defer s.previewSrvMu.Unlock()
	if s.previewSrv == nil {
		return ""
	}
	return s.previewPage(s.previewSrv, fp.path, fp.dark, fp.blame) + filepreview.LineFragment(line)
}

// goTo puts the editor's caret at a line from 1.
func (e *fileEdit) goTo(line int) {
	if line > 0 && e.st != nil { // a plugin's page has no lines
		e.st.GoTo(editor.Pos{Line: line - 1})
		e.autofocus = true
	}
}

func (s *Shell) noteRecent(ws, path string) {
	f := &s.files
	if f.recent == nil {
		f.recent = map[string][]string{}
	}
	list := []string{path}
	for _, p := range f.recent[ws] {
		if p != path && len(list) < 30 {
			list = append(list, p)
		}
	}
	f.recent[ws] = list
}
