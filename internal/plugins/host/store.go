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
	if !pkg.ValidName(name) || filepath.Base(version) != version || version == "." || version == ".." {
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
	tr := tar.NewReader(gz)
	for {
		if err := ctx.Err(); err != nil {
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
		if copyErr == nil {
			copyErr = out.Sync()
		}
		closeErr := out.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return "", err
		}
	}
	// Read through gzip's trailer as well: truncated/corrupt streams cannot commit.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir = h.storeDir(name, version)
	if _, err := os.Stat(dir); err == nil {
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
					return "", fmt.Errorf("version %s aliases the current store", version)
				}
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return "", readErr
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
	if raw, err := os.ReadFile(h.recordsPath()); err == nil {
		data, err := json.MarshalIndent(all, "", "  ")
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, data) {
			if err := atomicBytes(h.recordsPath(), data); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for name, rec := range all {
		if rec.StoreDir != "" {
			// An interrupted extraction/switch may leave a staging or old version
			// directory. Only the committed version can be used after restart.
			entries, err := os.ReadDir(filepath.Dir(rec.StoreDir))
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.IsDir() && entry.Name() != rec.Version {
					if err := os.RemoveAll(filepath.Join(filepath.Dir(rec.StoreDir), entry.Name())); err != nil {
						return err
					}
				}
			}
			continue
		}
		if rec.Incomplete {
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
			dir, err := h.extract(context.Background(), rec.Stored, rec.Name, rec.Version)
			if err != nil {
				return err
			}
			rec.StoreDir, rec.DshBundle = dir, p.Dsh.Bundle != nil
			rec.DshStore = true // every legacy install went through alcove-plugins
			rec.DshPending = rec.DshBundle && !h.DSH.Available()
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
