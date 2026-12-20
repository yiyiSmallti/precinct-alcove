package shell

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// archivedBlock is a fenced HTML, Markdown or chart block an assistant wrote.
type archivedBlock struct {
	sourceKey string
	title     string
	kind      string
	language  string
	content   string
}

// archivedFile is a generated .html/.md file the task left in its folder.
type archivedFile struct {
	sourceKey string
	relPath   string
	title     string
	kind      string
	language  string
}

// taskArtifactBatch is what one finished turn contributes to the library.
type taskArtifactBatch struct {
	workspaceID string
	taskID      string
	dir         string
	blocks      []archivedBlock
	files       []archivedFile
}

// archiveTaskOutputs queues the outputs of a finished turn for archiving.
// Parsing the transcript is cheap and happens here; file reads and writes
// happen on a background goroutine so the window never waits on disk.
func (s *Shell) archiveTaskOutputs(v *wsView, t *taskView) {
	if s.App == nil || s.App.Artifacts == nil || s.more().ArchiveOff || v == nil || t == nil || t.session == nil {
		return
	}
	entries := append([]*events.Entry(nil), t.session.Entries...)
	fallback := taskTitle(t)
	batch := taskArtifactBatch{
		workspaceID: v.ws.ID,
		taskID:      t.meta.ID,
		dir:         taskDir(v, t),
		blocks:      collectArtifactBlocks(entries, t.meta.ID, fallback),
		files:       collectArtifactFiles(entries, v.ws.ID, t.meta.ID, taskDir(v, t)),
	}
	if len(batch.blocks) == 0 && len(batch.files) == 0 {
		return
	}
	s.artifactQueue.enqueue(t.meta.ID, func() { s.runTaskArtifactBatch(batch) })
}

// taskArchiveQueue runs one task's archive batches in submission order, so
// versions of the same artifact are appended in turn order rather than
// racing on separate goroutines. Different tasks can archive in parallel.
type taskArchiveQueue struct {
	mu    sync.Mutex
	tails map[string]chan struct{}
}

func (q *taskArchiveQueue) enqueue(taskID string, work func()) {
	q.mu.Lock()
	if q.tails == nil {
		q.tails = map[string]chan struct{}{}
	}
	prev := q.tails[taskID]
	next := make(chan struct{})
	q.tails[taskID] = next
	q.mu.Unlock()
	go func() {
		if prev != nil {
			<-prev
		}
		defer func() {
			close(next)
			q.mu.Lock()
			if q.tails[taskID] == next {
				delete(q.tails, taskID)
			}
			q.mu.Unlock()
		}()
		work()
	}()
}

func collectArtifactBlocks(entries []*events.Entry, taskID, fallback string) []archivedBlock {
	collected := artifacts.CollectBlocks(entries, taskID, fallback)
	out := make([]archivedBlock, 0, len(collected))
	for _, b := range collected {
		out = append(out, archivedBlock{
			sourceKey: b.SourceKey,
			title:     b.Title,
			kind:      b.Kind,
			language:  b.Language,
			content:   b.Content,
		})
	}
	return out
}

func collectArtifactFiles(entries []*events.Entry, workspaceID, taskID, dir string) []archivedFile {
	if dir == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []archivedFile
	for _, f := range changesIn(entries).files {
		if f.deleted || f.outside {
			continue
		}
		rel, ok := safeTaskRel(dir, f.path)
		if !ok {
			continue
		}
		ext := strings.ToLower(filepath.Ext(rel))
		var kind, language string
		switch ext {
		case ".html", ".htm":
			kind, language = artifacts.KindHTML, "html"
		case ".md":
			kind, language = artifacts.KindMarkdown, "markdown"
		default:
			continue
		}
		slashRel := filepath.ToSlash(rel)
		if seen[slashRel] {
			continue
		}
		seen[slashRel] = true
		base := filepath.Base(rel)
		title := strings.TrimSuffix(base, filepath.Ext(base))
		if strings.TrimSpace(title) == "" {
			title = tx("未命名成果")
		}
		out = append(out, archivedFile{
			sourceKey: "task:" + taskID + ":file:" + slashRel,
			relPath:   rel,
			title:     title,
			kind:      kind,
			language:  language,
		})
	}
	return out
}

func safeTaskRel(dir, p string) (string, bool) {
	if strings.TrimSpace(p) == "" || strings.ContainsRune(p, 0) {
		return "", false
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	var abs string
	if filepath.IsAbs(p) {
		abs = filepath.Clean(p)
	} else {
		abs = filepath.Join(base, filepath.Clean(p))
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func (s *Shell) runTaskArtifactBatch(b taskArtifactBatch) {
	// If this process has not resolved every project secret of the
	// workspace, a transcript recovered after a restart may contain values
	// from 1Password/AWS/host env that are not in memory to mask. Do not
	// archive those old entries; resolving secrets at launch enables it.
	// Asked here, off the window's thread: it reads the keychain.
	if !s.App.ProjectSecretsReadyForArchive(b.workspaceID) {
		return
	}
	changed := false
	for _, blk := range b.blocks {
		_, did, err := s.App.ArchiveArtifact(artifacts.AddInput{
			WorkspaceID: b.workspaceID,
			TaskID:      b.taskID,
			SourceKey:   blk.sourceKey,
			Title:       blk.title,
			Kind:        blk.kind,
			Language:    blk.language,
			Content:     []byte(blk.content),
		})
		if err == nil && did {
			changed = true
		}
	}
	if len(b.files) > 0 && b.dir != "" {
		rootReal, rootErr := filepath.EvalSymlinks(b.dir)
		if rootErr == nil {
			for _, f := range b.files {
				abs := filepath.Join(b.dir, f.relPath)
				fileReal, err := filepath.EvalSymlinks(abs)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(rootReal, fileReal)
				if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
					continue
				}
				content, ok := readArtifactFile(fileReal)
				if !ok {
					continue
				}
				_, did, err := s.App.ArchiveArtifact(artifacts.AddInput{
					WorkspaceID:      b.workspaceID,
					TaskID:           b.taskID,
					SourceKey:        f.sourceKey,
					Title:            f.title,
					Kind:             f.kind,
					Language:         f.language,
					OriginalFileName: filepath.Base(f.relPath),
					Content:          content,
				})
				if err == nil && did {
					changed = true
				}
			}
		}
	}
	if changed {
		s.post(func() {
			if s.page == PageArtifacts {
				s.loadArtifacts()
			}
		})
	}
}

func readArtifactFile(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > artifacts.MaxContentBytes {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, artifacts.MaxContentBytes+1))
	if err != nil || len(b) == 0 || len(b) > artifacts.MaxContentBytes {
		return nil, false
	}
	return b, true
}
