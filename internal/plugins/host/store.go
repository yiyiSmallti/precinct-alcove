package host

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func (h *Host) storeDir(name, version string) string {
	return filepath.Join(h.Dir, filepath.FromSlash(name), version)
}

// PackageDir keeps the legacy location usable when an archive was lost before
// migration. Newly installed plugins never depend on dsh's node_modules.
func (h *Host) PackageDir(rec Installed) string {
	if rec.StoreDir != "" {
		return rec.StoreDir
	}
	if h.DSH == nil {
		return ""
	}
	return h.DSH.PackageDir(StoreProfile, rec.Name)
}

func (h *Host) currentPath(name string) string {
	return filepath.Join(h.Dir, filepath.FromSlash(name), "current")
}

// extract never writes through archive links. The private tree is published
// only after every entry has been checked and written, including executable bits.
func (h *Host) extract(ctx context.Context, archive, name, version string) (dir string, err error) {
	if !pkg.ValidName(name) || !pkg.ValidSegment(version) {
		return "", errors.New("invalid store name or version")
	}
	parent := filepath.Dir(h.storeDir(name, version))
	if raw, err := os.ReadFile(h.currentPath(name)); err == nil {
		var current Installed
		if err := json.Unmarshal(raw, &current); err != nil {
			return "", err
		}
		if current.Name != name {
			return "", fmt.Errorf("package %q aliases installed %q", name, current.Name)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, ".extract-")
	if err != nil {
		return "", err
	}
	defer func() {
		os.RemoveAll(tmp)
		if err != nil {
			os.Remove(parent)
			if filepath.Dir(parent) != h.Dir {
				os.Remove(filepath.Dir(parent))
			}
		}
	}()
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	// Files are synced by a few workers while the archive is read on: one
	// fsync after another costs a journal commit each. Every file is synced
	// before anything is published, as before; wait runs before the tree is
	// removed on failure.
	syncer := newSyncer()
	defer syncer.wait()
	tr := tar.NewReader(gz)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := syncer.err(); err != nil {
			return "", err
		}
		entry, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		rel, err := pkg.ArchivePath(entry)
		if err != nil {
			return "", err
		}
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		inside, err := filepath.Rel(tmp, dst)
		if err != nil || !filepath.IsLocal(inside) {
			return "", fmt.Errorf("archive entry escapes root: %q", entry.Name)
		}
		if entry.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(out, tr)
		if copyErr == nil {
			copyErr = out.Chmod(0o644 | os.FileMode(entry.Mode)&0o111)
		}
		if copyErr != nil {
			return "", errors.Join(copyErr, out.Close())
		}
		syncer.syncAndClose(out)
	}
	if err := syncer.wait(); err != nil {
		return "", err
	}
	// Read through gzip's trailer as well: truncated/corrupt streams cannot commit.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest, err := sig.Digest(archive)
	if err != nil {
		return "", err
	}
	stamp := []byte(hex.EncodeToString(digest))
	if err := os.WriteFile(filepath.Join(tmp, ".alcove-archive-sha256"), stamp, 0600); err != nil {
		return "", err
	}
	dir = h.storeDir(name, version)
	if _, err := os.Stat(dir); err == nil {
		if raw, err := os.ReadFile(filepath.Join(dir, ".alcove-archive-sha256")); err == nil && bytes.Equal(raw, stamp) {
			return dir, nil
		}
		// A process may have died after publishing an uncommitted version.
		var current Installed
		raw, readErr := os.ReadFile(h.currentPath(name))
		if readErr == nil {
			if err := json.Unmarshal(raw, &current); err != nil {
				return "", err
			}
			if current.StoreDir != "" {
				active, activeErr := os.Stat(current.StoreDir)
				candidate, candidateErr := os.Stat(dir)
				if activeErr != nil {
					return "", activeErr
				}
				if candidateErr != nil {
					return "", candidateErr
				}
				if os.SameFile(active, candidate) {
					// Pre-per-profile releases did not stamp extracted trees. An exact
					// retained archive can resume their pending removal without replacing
					// any files underneath a runtime.
					if current.Name == name && current.Version == version && current.SHA256 == string(stamp) {
						return dir, nil
					}
					return "", fmt.Errorf("version %s aliases the current store", version)
				}
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return "", readErr
		}
		// Never overwrite a published version which a runtime may still use.
		if _, err := os.Stat(filepath.Join(dir, ".alcove-archive-sha256")); err == nil {
			return "", fmt.Errorf("version %s already contains a different archive", version)
		}
		if err := h.checkVersionDir(name, dir); err != nil {
			return "", err
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	return dir, nil
}

func atomicJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return atomicBytes(path, data)
}

func atomicBytes(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Migrate trusts the recorded digest of an already accepted archive, not an
// unsigned replacement downloaded later. Missing archives keep the old path.
func (h *Host) Migrate() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	all, err := h.load()
	if err != nil {
		return err
	}
	if _, err := os.Stat(h.recordsPath()); err == nil {
		// The index can already contain migrated fields while an interrupted
		// write left the authoritative current marker in the old format.
		if err := h.save(all); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for name, rec := range all {
		if rec.StoreDir != "" || rec.Incomplete || rec.LegacyCheckedVersion == rec.Version {
			continue
		}
		old := rec
		migrate := func() error {
			digest, err := sig.Digest(rec.Stored)
			if err != nil {
				return err
			}
			if hex.EncodeToString(digest) != rec.SHA256 {
				return errors.New("kept archive digest differs from install record")
			}
			p, err := pkg.Inspect(rec.Stored)
			if err != nil {
				return err
			}
			if p.Name != rec.Name || p.Version != rec.Version {
				return errors.New("kept archive identity differs from install record")
			}
			if problems := p.DependencyProblems(); len(problems) != 0 {
				rec.LegacyCheckedVersion = rec.Version
				all[name] = rec
				if err := h.save(all); err != nil {
					return err
				}
				return fmt.Errorf("self-contained dependency check: %v", problems)
			}
			dir, err := h.extract(context.Background(), rec.Stored, rec.Name, rec.Version)
			if err != nil {
				return err
			}
			rec.StoreDir, rec.DshBundle = dir, p.Dsh.Bundle != nil
			rec.DshStore = true // every legacy install went through alcove-plugins
			rec.DshPending = rec.DshBundle && !h.DSH.Available()
			rec.DshPendingProfiles = nil
			h.migratePending(&rec)
			if p.Alcove != nil {
				rec.SkillDirs = p.Alcove.SkillDirs
			}
			all[name] = rec
			if err := h.save(all); err != nil {
				rec = old
				all[name] = old
				os.RemoveAll(dir)
				return err
			}
			return nil
		}
		if err := migrate(); err != nil {
			if h.Log != nil {
				h.Log(fmt.Sprintf("plugin %s: store migration skipped; keeping legacy dsh path: %v", name, err))
			}
		} else if h.Log != nil {
			h.Log(fmt.Sprintf("plugin %s: migrated kept archive to %s", name, rec.StoreDir))
		}
	}
	return nil
}

// checkVersionDir refuses metadata aliases, traversal and symlinked parents.
// Every recursive deletion is confined to a version strictly inside Dir/name.
func (h *Host) checkVersionDir(name, dir string) error {
	if !pkg.ValidName(name) {
		return fmt.Errorf("invalid store name %q", name)
	}
	root, err := filepath.Abs(h.Dir)
	if err != nil {
		return err
	}
	parent := filepath.Join(root, filepath.FromSlash(name))
	candidate, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(parent, candidate)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.ContainsAny(rel, `/\`) || (!pkg.ValidSegment(rel) && !strings.HasPrefix(rel, ".extract-")) {
		return fmt.Errorf("refusing store deletion outside plugin %q: %s", name, dir)
	}
	for path := candidate; path != root; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked plugin store: %s", path)
		}
	}
	return nil
}

// PruneVersions reclaims retired versions, including those left after uninstall.
// The app supplies live runtime references; a nil callback conservatively keeps
// everything. Host operations never retire files underneath running processes.
func (h *Host) PruneVersions(inUse func(dir string) bool) error {
	if inUse == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	all, err := h.load()
	if err != nil {
		return err
	}
	roots, err := os.ReadDir(h.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range roots {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "@") {
			scoped, err := os.ReadDir(filepath.Join(h.Dir, name))
			if err != nil {
				return err
			}
			for _, child := range scoped {
				if child.IsDir() && pkg.ValidName(name+"/"+child.Name()) {
					names = append(names, name+"/"+child.Name())
				}
			}
		} else if pkg.ValidName(name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		parent := filepath.Join(h.Dir, filepath.FromSlash(name))
		entries, err := os.ReadDir(parent)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(parent, entry.Name())
			if rec, ok := all[name]; ok && filepath.Clean(rec.StoreDir) == filepath.Clean(dir) {
				continue
			}
			if err := h.checkVersionDir(name, dir); err != nil {
				return err
			}
			// Settings and inbox also live below plugins/. Only an extracted
			// package identity (or its abandoned extraction) is a version tree.
			if !strings.HasPrefix(entry.Name(), ".extract-") {
				raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				var identity struct{ Name, Version string }
				if json.Unmarshal(raw, &identity) != nil || identity.Name != name || identity.Version != entry.Name() {
					continue
				}
			}
			if inUse(dir) {
				continue
			}
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
		}
		// Remove only empty package/scope directories, never their other contents.
		_ = os.Remove(parent)
		if strings.HasPrefix(name, "@") {
			_ = os.Remove(filepath.Dir(parent))
		}
	}
	return nil
}

// syncer syncs and closes files on a few goroutines; the first error wins.
type syncer struct {
	files chan *os.File
	done  sync.WaitGroup
	mu    sync.Mutex
	first error
	once  sync.Once
}

// syncWorkers bounds the files being synced, and so the open descriptors.
const syncWorkers = 8

func newSyncer() *syncer {
	s := &syncer{files: make(chan *os.File, syncWorkers)}
	for range syncWorkers {
		s.done.Add(1)
		go func() {
			defer s.done.Done()
			for f := range s.files {
				s.fail(errors.Join(f.Sync(), f.Close()))
			}
		}()
	}
	return s
}

func (s *syncer) fail(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.first == nil {
		s.first = err
	}
	s.mu.Unlock()
}

func (s *syncer) err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.first
}

// syncAndClose hands f over; it is synced and closed in the background.
func (s *syncer) syncAndClose(f *os.File) { s.files <- f }

// wait returns once every file handed over is synced and closed, with the
// first error. It may be called more than once.
func (s *syncer) wait() error {
	s.once.Do(func() {
		close(s.files)
		s.done.Wait()
	})
	return s.err()
}
