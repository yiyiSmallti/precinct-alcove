package shell

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type paletteLookup struct {
	query, ws, dir string
	cancel         context.CancelFunc
	rows           []command
	pending        int
	notice         string
}

func (p *paletteState) stopSearch() {
	if p.lookup != nil {
		p.lookup.cancel()
		p.lookup = nil
	}
}

func (s *Shell) lookupPalette() []command {
	p := &s.palette
	scope, q := paletteScope(p.query)
	if !p.open || scope != "" || q == "" || len(p.query) > 2048 {
		p.stopSearch()
		return nil
	}
	var ws, dir string
	if v := s.pageView(); v != nil {
		ws = v.ws.ID
		if !s.isRemote() {
			dir = taskDir(v, v.tasks[v.current])
		}
	}
	if old := p.lookup; old != nil && old.query == q && old.ws == ws && old.dir == dir {
		return old.rows
	}
	p.stopSearch()
	ctx, cancel := context.WithCancel(context.Background())
	search := &paletteLookup{query: q, ws: ws, dir: dir, cancel: cancel}
	p.lookup = search
	start := func(id, label string, fn PaletteSource) {
		if fn == nil {
			return
		}
		search.pending++
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			hits, err := fn(ctx, ws, q)
			if ctx.Err() != nil {
				return
			}
			s.post(func() {
				if s.palette.lookup != search || !s.palette.open {
					return
				}
				search.pending--
				if err != nil {
					var partial *palettePartial
					if errors.As(err, &partial) {
						search.notice = partial.notice
					} else {
						search.notice = label + tx("搜索失败")
					}
				}
				for _, hit := range hits[:min(40, len(hits))] {
					if hit.Open == nil || hit.Title == "" || hit.ID == "" {
						continue
					}
					icon := icSearch
					switch id {
					case "file":
						icon = icFile
					case "issue":
						icon = icBoard
					case "port":
						icon = icGlobe
					case "chat", "chat-content":
						icon = icAgent
					}
					search.rows = append(search.rows, command{source: id, key: "lookup:" + id + ":" + hit.ID, title: hit.Title, sub: label + " · " + hit.Detail, alias: q, icon: icon, run: hit.Open})
				}
			})
		}()
	}
	start("chat", tx("聊天"), s.chatSource())
	start("chat-content", tx("聊天内容"), s.PaletteSources.Chats)
	start("issue", "Issue", s.PaletteSources.Issues)
	start("port", tx("端口"), s.PaletteSources.Ports)
	if filepath.IsAbs(dir) && filepath.Dir(dir) != dir {
		start("file", tx("文件"), s.fileSource(dir))
	}
	return nil
}

// paletteCache keeps what one opening of the palette read from disk, so each
// letter typed doesn't read it again. A nil one keeps nothing.
type paletteCache struct {
	mu      sync.Mutex
	texts   map[string][]string // a saved conversation's messages, by document
	files   map[string][]string // a folder's files, relative and slashed
	partial map[string]bool     // the folder's listing was truncated
	pending map[string]*fileListJob
}

// fileListJob is one folder listing shared by the queries typed while it runs:
// a canceled query doesn't restart a big folder's walk for the next letter.
type fileListJob struct {
	done    chan struct{}
	files   []string
	partial bool
	err     error
}

// palettePartial reports a source's results are usable but incomplete.
type palettePartial struct{ notice string }

func (e *palettePartial) Error() string { return e.notice }

func newPaletteCache() *paletteCache {
	return &paletteCache{texts: map[string][]string{}, files: map[string][]string{}, partial: map[string]bool{}, pending: map[string]*fileListJob{}}
}

func (p *paletteCache) messages(doc paletteChatDocument) []string {
	if p == nil {
		return doc.load()
	}
	p.mu.Lock()
	texts, ok := p.texts[doc.id]
	p.mu.Unlock()
	if !ok {
		texts = doc.load()
		p.mu.Lock()
		p.texts[doc.id] = texts
		p.mu.Unlock()
	}
	return texts
}

// A non-git folder can be a home directory: cap its listing in count and time
// so the palette stays useful instead of walking everything. A repository's
// git listing gets longer: a large tracked tree is searched whole.
const (
	maxListFiles   = 4000
	maxListEntries = 20000
	maxListTime    = 2 * time.Second
	maxGitListTime = 15 * time.Second
)

func (p *paletteCache) list(ctx context.Context, dir string) ([]string, bool, error) {
	if p == nil {
		return listFiles(ctx, dir)
	}
	p.mu.Lock()
	if files, ok := p.files[dir]; ok {
		partial := p.partial[dir]
		p.mu.Unlock()
		return files, partial, nil
	}
	if job := p.pending[dir]; job != nil {
		p.mu.Unlock()
		select {
		case <-job.done:
			return job.files, job.partial, job.err
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if p.pending == nil {
		p.pending = map[string]*fileListJob{}
	}
	job := &fileListJob{done: make(chan struct{})}
	p.pending[dir] = job
	p.mu.Unlock()
	go func() {
		// Keep listing when one query is superseded, bounded by its own time
		// and entry limits, so the next letter waits on the same walk.
		lctx, cancel := context.WithTimeout(context.Background(), maxGitListTime)
		defer cancel()
		files, partial, err := listFiles(lctx, dir)
		p.mu.Lock()
		if err == nil {
			p.files[dir] = files
			if partial {
				if p.partial == nil {
					p.partial = map[string]bool{}
				}
				p.partial[dir] = true
			}
		}
		job.files, job.partial, job.err = files, partial, err
		delete(p.pending, dir)
		p.mu.Unlock()
		close(job.done)
	}()
	select {
	case <-job.done:
		return job.files, job.partial, job.err
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// listFiles lists a folder's files: what git doesn't ignore in a repository,
// elsewhere everything but hidden files. Links and dependency trees are not
// entered. A non-git folder too big to list in maxListTime or its caps is
// returned in part with truncated set. A repository is never cut down before
// matching, so a large tracked tree stays searchable; its git listing may
// take up to maxGitListTime.
func listFiles(ctx context.Context, dir string) ([]string, bool, error) {
	return listFilesLimited(ctx, dir, maxListFiles, maxListEntries)
}

func listFilesLimited(ctx context.Context, dir string, maxFiles, maxEntries int) (files []string, truncated bool, err error) {
	// The folder's own config must not get to run its file monitor.
	gitCtx, cancelGit := context.WithTimeout(ctx, maxGitListTime)
	defer cancelGit()
	cmd := exec.CommandContext(gitCtx, "git", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate")
	cmd.Dir = dir
	if out, err := cmd.Output(); err == nil {
		for _, rel := range strings.Split(string(out), "\x00") {
			if rel != "" && !strings.Contains("/"+rel, "/node_modules/") {
				files = append(files, rel)
			}
		}
		return files, false, nil
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if gitCtx.Err() != nil {
		return nil, false, gitCtx.Err()
	}
	walkCtx, cancelWalk := context.WithTimeout(ctx, maxListTime)
	defer cancelWalk()
	visited := 0
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if walkCtx.Err() != nil {
			return walkCtx.Err()
		}
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if path == dir {
			return nil
		}
		visited++
		if visited > maxEntries {
			truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if len(files) >= maxFiles {
			truncated = true
			return fs.SkipAll
		}
		if rel, err := filepath.Rel(dir, path); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return files, true, nil
	}
	return files, truncated, err
}

// fileSource matches paths relative to the active task's worktree, those
// whose name matches first. Like the file tree, opening one keeps within the
// existing preview and unsaved-edit flow.
func (s *Shell) fileSource(dir string) PaletteSource {
	cache := s.palette.cache
	return func(ctx context.Context, ws, q string) ([]PaletteHit, error) {
		words := strings.Fields(strings.ToLower(filepath.ToSlash(q)))
		files, partial, err := cache.list(ctx, dir)
		if err != nil {
			return nil, err
		}
		var notice error
		if partial {
			notice = &palettePartial{notice: tx("目录较大，文件列表已截断，只搜索了部分文件")}
		}
		var tiers [4][]string
		for i, rel := range files {
			if i%1024 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			name := strings.ToLower(pathpkg.Base(rel))
			tier := 3
			switch {
			case !matchesWords(words, rel):
				continue
			case len(words) > 0 && name == words[0]:
				tier = 0
			case len(words) > 0 && strings.HasPrefix(name, words[0]):
				tier = 1
			case matchesWords(words, name):
				tier = 2
			}
			tiers[tier] = append(tiers[tier], rel)
		}
		var hits []PaletteHit
		for _, rel := range slices.Concat(tiers[:]...) {
			if len(hits) >= 40 || ctx.Err() != nil {
				break
			}
			path := filepath.Join(dir, filepath.FromSlash(rel))
			// git still lists a file removed but not committed.
			if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
				continue
			}
			hits = append(hits, PaletteHit{ID: rel, Title: filepath.Base(path), Detail: rel, Open: func() {
				v := s.views[ws]
				if v == nil || s.isRemote() || dir != taskDir(v, v.tasks[v.current]) {
					return
				}
				s.focus(ws)
				if !s.askUnsaved(v, path, 0) && !s.switchToFile(v, path) {
					s.openPath(ws, path)
				}
			}})
		}
		return hits, notice
	}
}

type paletteChatDocument struct {
	id, title string
	texts     []string
	load      func() []string
	open      func()
}

// Copy just immutable text references while holding the shell lock. Tool
// arguments, reasoning, credentials and unpublished drafts are not indexed.
func (s *Shell) chatSource() PaletteSource {
	var docs []paletteChatDocument
	cache := s.palette.cache
	a := s.App
	local := a != nil && !s.isRemote()
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		if v == nil {
			if local {
				for _, meta := range s.index[w.ID] {
					id := meta.ID
					docs = append(docs, paletteChatDocument{id: "task:" + w.ID + "/" + id, title: meta.Title, load: func() []string {
						var snap events.Snapshot
						if a.Tasks.LoadTranscript(w.ID, id, &snap) != nil {
							return nil
						}
						var texts []string
						for _, e := range snap.Entries {
							if e.Kind == events.User || e.Kind == events.Assistant {
								texts = append(texts, e.Text)
							}
						}
						return texts
					}, open: func() {
						if s.isRemote() {
							return
						}
						if view := s.view(w.ID); view != nil && view.tasks[id] != nil {
							s.openTask(view, id)
						}
					}})
				}
			}
			continue
		}
		for _, tk := range ordered(v) {
			if tk.session == nil {
				continue
			}
			id := tk.meta.ID
			doc := paletteChatDocument{id: "task:" + w.ID + "/" + id, title: taskTitle(tk), open: func() {
				if s.views[w.ID] == v && v.tasks[id] == tk {
					s.openTask(v, id)
				}
			}}
			for _, e := range tk.session.Entries {
				if e.Kind == events.User || e.Kind == events.Assistant {
					doc.texts = append(doc.texts, e.Text)
				}
			}
			if len(doc.texts) > 0 {
				docs = append(docs, doc)
			}
		}
	}
	if plugin := s.assistantPlugin(); plugin != "" {
		if ch := s.chats[plugin]; ch != nil {
			doc := paletteChatDocument{id: "index", title: s.agentName(), open: func() { s.openInboxLocked(plugin) }}
			for _, e := range ch.entries {
				if e.item != nil {
					doc.texts = append(doc.texts, e.item.Text)
				} else if e.out != nil {
					doc.texts = append(doc.texts, e.out.text)
				}
			}
			docs = append(docs, doc)
		}
	}
	for _, ct := range s.bots.contacts {
		if ct.ID == bots.IndexID || ct.Source == bots.SourceLocalAgent {
			continue
		}
		page := botPage(ct.Home, ct.ID)
		doc := paletteChatDocument{id: page, title: ct.Name, open: func() { s.openBotHistory(ct) }}
		for _, m := range s.bots.convs[page].Messages {
			doc.texts = append(doc.texts, m.Text)
		}
		if ct.Last != nil {
			doc.texts = append(doc.texts, ct.Last.Text)
		}
		if local && a.Chats != nil && a.OrgChats != nil {
			doc.load = func() []string {
				conv, err := a.BotConversation(ct.Home, ct.ID)
				if err != nil {
					return nil
				}
				var texts []string
				for _, m := range conv.Messages {
					texts = append(texts, m.Text)
				}
				return texts
			}
		}
		docs = append(docs, doc)
	}
	return func(ctx context.Context, ws, q string) ([]PaletteHit, error) {
		words := strings.Fields(strings.ToLower(q))
		var hits []PaletteHit
		if len(words) == 0 {
			return nil, nil
		}
		for _, doc := range docs {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if doc.load != nil {
				if texts := cache.messages(doc); len(texts) > 0 {
					doc.texts = texts
				}
			}
			for i := len(doc.texts) - 1; i >= 0; i-- {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				text := doc.texts[i]
				if !matchesWords(words, text) {
					continue
				}
				start := max(0, strings.Index(strings.ToLower(text), words[0])-36)
				if start >= len(text) {
					start = 0
				}
				for start > 0 && !utf8.RuneStart(text[start]) {
					start--
				}
				snippet := strings.Join(strings.Fields(clip(text[start:], 180)), " ")
				hits = append(hits, PaletteHit{ID: doc.id, Title: snippet, Detail: doc.title, Open: doc.open})
				break
			}
			if len(hits) >= 40 {
				break
			}
		}
		return hits, nil
	}
}
