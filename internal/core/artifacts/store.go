package artifacts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type indexFile struct {
	Version    int         `json:"version"`
	Artifacts  []Artifact  `json:"artifacts"`
	Tombstones []Tombstone `json:"tombstones,omitempty"`
}

// Store keeps artifact metadata and source files under <data>/artifacts.
type Store struct {
	Dir        string
	Secrets    credentials.SecretStore
	HTTPClient HTTPDoer
	Now        func() time.Time
	// Redact masks secret values before content is stored or read.
	Redact    func(string) string
	mu        sync.Mutex
	publishMu sync.Mutex
}

func (s *Store) redactText(text string) string {
	if s.Redact == nil || text == "" {
		return text
	}
	return s.Redact(text)
}

func (s *Store) redactBytes(b []byte) []byte {
	if s.Redact == nil || len(b) == 0 {
		return b
	}
	return []byte(s.Redact(string(b)))
}

func (s *Store) isTombstoned(idx indexFile, workspaceID, sourceKey, hash string) bool {
	for _, t := range idx.Tombstones {
		if t.WorkspaceID == workspaceID && t.SourceKey == sourceKey && t.Hash == hash {
			return true
		}
	}
	return false
}

// NewStore returns the artifact store under dataDir.
func NewStore(dataDir string, secrets credentials.SecretStore) *Store {
	return &Store{
		Dir:     filepath.Join(dataDir, "artifacts"),
		Secrets: secrets,
		Now:     time.Now,
	}
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) indexPath() string { return filepath.Join(s.Dir, "index.json") }

func (s *Store) readIndex() (indexFile, error) {
	var idx indexFile
	b, err := os.ReadFile(s.indexPath())
	if errors.Is(err, os.ErrNotExist) {
		return indexFile{Version: 1}, nil
	}
	if err != nil {
		return idx, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return indexFile{Version: 1}, nil
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return idx, fmt.Errorf("读取成果索引失败：%w", err)
	}
	if idx.Version == 0 {
		idx.Version = 1
	}
	return idx, nil
}

func backupPath(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path+".bak", b, 0o600)
}

func (s *Store) writeIndex(idx indexFile) error {
	idx.Version = 1
	sort.SliceStable(idx.Artifacts, func(i, j int) bool { return idx.Artifacts[i].ID < idx.Artifacts[j].ID })
	if err := backupPath(s.indexPath()); err != nil {
		return err
	}
	return fsutil.WriteJSON(s.indexPath(), idx, 0o600)
}

func newArtifactID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "art-" + hex.EncodeToString(b[:])
}

func safeID(id string) bool {
	return id != "" && filepath.Base(id) == id && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

func (s *Store) sourcePath(id string, v Version, kind, lang string) string {
	ext := v.Ext
	if ext == "" {
		ext = sourceExt(kind, lang)
	}
	return filepath.Join(s.Dir, "files", id, fmt.Sprintf("v%d%s", v.Number, ext))
}

func (s *Store) previewPath(id string, n int) string {
	return filepath.Join(s.Dir, "files", id, fmt.Sprintf("v%d.preview.html", n))
}

func copyBytes(b []byte) []byte { return append([]byte(nil), b...) }

// Add archives content and returns the artifact, whether anything changed,
// and an error.
func (s *Store) Add(in AddInput) (Artifact, bool, error) {
	if len(in.Content) == 0 {
		return Artifact{}, false, &Error{Msg: "成果内容为空"}
	}
	if len(in.Content) > MaxContentBytes {
		return Artifact{}, false, &Error{Msg: "成果超过 10 MB 上限"}
	}
	// Redaction deliberately skips very short or common secret values
	// (see projectsecrets.RememberDistinct): masking words like "test",
	// "true" or "3000" would rewrite ordinary prose and generated HTML.
	in.Content = s.redactBytes(in.Content)
	in.Title = s.redactText(in.Title)
	in.OriginalFileName = s.redactText(in.OriginalFileName)
	kind, lang, err := normalizeKind(in.Kind, in.Language)
	if err != nil {
		return Artifact{}, false, err
	}
	title := strings.TrimSpace(in.Title)
	orig := cleanFileName(in.OriginalFileName)
	if title == "" {
		title = strings.TrimSuffix(orig, filepath.Ext(orig))
	}
	if title == "" {
		title = "未命名成果"
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	sourceKey := strings.TrimSpace(in.SourceKey)
	if sourceKey == "" {
		sourceKey = "sha256:" + contentHash(in.Content)
	}
	hash := contentHash(in.Content)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.readIndex()
	if err != nil {
		return Artifact{}, false, err
	}
	if s.isTombstoned(idx, in.WorkspaceID, sourceKey, hash) {
		return Artifact{}, false, nil
	}
	for i := range idx.Artifacts {
		a := &idx.Artifacts[i]
		if a.WorkspaceID != in.WorkspaceID || a.SourceKey != sourceKey {
			continue
		}
		latest, ok := a.Latest()
		if ok && latest.Hash == hash {
			changed := false
			if a.Title != title {
				a.Title, changed = title, true
			}
			if orig != "" && a.OriginalFileName != orig {
				a.OriginalFileName, changed = orig, true
			}
			if a.TaskID != in.TaskID && in.TaskID != "" {
				a.TaskID, changed = in.TaskID, true
			}
			if changed {
				a.UpdatedAt = now
				if err := s.writeIndex(idx); err != nil {
					return Artifact{}, false, err
				}
			}
			return cloneArtifact(*a), changed, nil
		}
		v := Version{Number: 1, Hash: hash, ByteSize: len(in.Content), CreatedAt: now, Ext: sourceExt(kind, lang)}
		if ok {
			v.Number = latest.Number + 1
		}
		if err := s.writeVersionFile(*a, v, in.Content, kind, lang); err != nil {
			return Artifact{}, false, err
		}
		a.TaskID = in.TaskID
		a.Title = title
		a.Kind = kind
		a.Language = lang
		a.ContentType = contentTypeOf(kind)
		a.OriginalFileName = orig
		a.UpdatedAt = now
		a.Versions = append(a.Versions, v)
		if err := s.writeIndex(idx); err != nil {
			return Artifact{}, false, err
		}
		return cloneArtifact(*a), true, nil
	}
	a := Artifact{
		ID: newArtifactID(), WorkspaceID: in.WorkspaceID, TaskID: in.TaskID, SourceKey: sourceKey,
		Title: title, Kind: kind, Language: lang, ContentType: contentTypeOf(kind),
		OriginalFileName: orig, CreatedAt: now, UpdatedAt: now,
		Versions: []Version{{Number: 1, Hash: hash, ByteSize: len(in.Content), CreatedAt: now, Ext: sourceExt(kind, lang)}},
	}
	if err := s.writeVersionFile(a, a.Versions[0], in.Content, kind, lang); err != nil {
		return Artifact{}, false, err
	}
	idx.Artifacts = append(idx.Artifacts, a)
	if err := s.writeIndex(idx); err != nil {
		_ = os.RemoveAll(filepath.Join(s.Dir, "files", a.ID))
		return Artifact{}, false, err
	}
	return cloneArtifact(a), true, nil
}

func (s *Store) writeVersionFile(a Artifact, v Version, content []byte, kind, lang string) error {
	p := s.sourcePath(a.ID, v, kind, lang)
	return fsutil.WriteFile(p, content, 0o600)
}

// List returns artifacts, newest first.
func (s *Store) List() ([]Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.readIndex()
	if err != nil {
		return nil, err
	}
	out := make([]Artifact, 0, len(idx.Artifacts))
	for _, a := range idx.Artifacts {
		out = append(out, cloneArtifact(a))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Get returns one artifact.
func (s *Store) Get(id string) (Artifact, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.readIndex()
	if err != nil {
		return Artifact{}, false, err
	}
	for _, a := range idx.Artifacts {
		if a.ID == id {
			return cloneArtifact(a), true, nil
		}
	}
	return Artifact{}, false, nil
}

// VersionContent reads a version's source content.
func (s *Store) VersionContent(a Artifact, n int) ([]byte, error) {
	v, ok := a.FindVersion(n)
	if !ok {
		return nil, &Error{Msg: "找不到这个成果版本"}
	}
	if !safeID(a.ID) {
		return nil, &Error{Msg: "成果编号无效"}
	}
	b, err := os.ReadFile(s.sourcePath(a.ID, v, a.Kind, a.Language))
	if err != nil {
		return nil, fmt.Errorf("读取成果版本失败：%w", err)
	}
	return s.redactBytes(b), nil
}

// EnsurePreviewFile writes and returns a rendered standalone HTML file for
// preview through the local file preview server.
func (s *Store) EnsurePreviewFile(id string, n int) (string, error) {
	a, ok, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", &Error{Msg: "成果不存在"}
	}
	if !safeID(a.ID) {
		return "", &Error{Msg: "成果编号无效"}
	}
	htmlBytes, err := s.PreviewHTML(a, n)
	if err != nil {
		return "", err
	}
	p := s.previewPath(a.ID, n)
	if err := fsutil.WriteFile(p, htmlBytes, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// ExportFile returns a safe single-file name and the rendered HTML bytes.
func (s *Store) ExportFile(id string, n int) (string, []byte, error) {
	a, ok, err := s.Get(id)
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, &Error{Msg: "成果不存在"}
	}
	htmlBytes, err := s.PreviewHTML(a, n)
	if err != nil {
		return "", nil, err
	}
	base := strings.TrimSuffix(cleanFileName(a.OriginalFileName), filepath.Ext(a.OriginalFileName))
	if base == "" {
		base = cleanFileName(a.Title)
	}
	if base == "" {
		base = a.ID
	}
	base = sanitizeExportName(base)
	if base == "" {
		base = a.ID
	}
	return base + ".html", htmlBytes, nil
}

func sanitizeExportName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r < 0x20 || r == 0x7f:
		case strings.ContainsRune(`/\:*?"<>|`, r):
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimRight(b.String(), ". "), " ")
	if r := []rune(out); len(r) > 80 {
		out = string(r[:80])
	}
	return out
}

// Delete removes a local artifact and all its versions. An artifact with
// live remote copies must be retracted first so no remote copy is orphaned.
func (s *Store) Delete(id string) error { return s.delete(id, false) }

// DeleteLocalOnly removes a local artifact and all its versions while
// leaving any remote publications in place. The caller must have warned the
// user that the online copies remain reachable and asked for confirmation.
func (s *Store) DeleteLocalOnly(id string) error { return s.delete(id, true) }

func (s *Store) delete(id string, keepRemote bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.readIndex()
	if err != nil {
		return err
	}
	var removed *Artifact
	out := idx.Artifacts[:0]
	for _, a := range idx.Artifacts {
		if a.ID == id {
			copy := a
			removed = &copy
			continue
		}
		out = append(out, a)
	}
	if removed == nil {
		return &Error{Msg: "成果不存在"}
	}
	if len(removed.Publications) > 0 && !keepRemote {
		return &Error{Msg: "这个成果还有未撤回的远端发布，请先撤回再删除"}
	}
	for _, v := range removed.Versions {
		if v.Hash == "" {
			continue
		}
		if s.isTombstoned(idx, removed.WorkspaceID, removed.SourceKey, v.Hash) {
			continue
		}
		idx.Tombstones = append(idx.Tombstones, Tombstone{
			WorkspaceID: removed.WorkspaceID,
			SourceKey:   removed.SourceKey,
			Hash:        v.Hash,
		})
	}
	idx.Artifacts = out
	if err := s.writeIndex(idx); err != nil {
		return err
	}
	if safeID(id) {
		if err := os.RemoveAll(filepath.Join(s.Dir, "files", id)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) updateArtifact(id string, fn func(*Artifact) error) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.readIndex()
	if err != nil {
		return Artifact{}, err
	}
	for i := range idx.Artifacts {
		if idx.Artifacts[i].ID != id {
			continue
		}
		if err := fn(&idx.Artifacts[i]); err != nil {
			return Artifact{}, err
		}
		if err := s.writeIndex(idx); err != nil {
			return Artifact{}, err
		}
		return cloneArtifact(idx.Artifacts[i]), nil
	}
	return Artifact{}, &Error{Msg: "成果不存在"}
}
