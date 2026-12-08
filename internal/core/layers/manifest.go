package layers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Entry is one regular file of a workspace folder as last recorded in
// `main`: the same fields Cloister's sync scan keeps.
type Entry struct {
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"` // UnixNano
	Mode    int    `json:"mode"`  // 0o644 or 0o755
	SHA256  string `json:"sha256"`
}

// Manifest maps a slash path relative to the folder to its entry.
type Manifest map[string]Entry

// tmpPrefix marks the temporary files a merge back writes before renaming
// them into place; scans skip them, as they skip Cloister's own.
const tmpPrefix = ".alcove-layer-tmp-"

var skipPrefixes = []string{tmpPrefix, ".cloister-tmp-"}

func skipped(name string) bool {
	for _, p := range skipPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// Scan lists dir's regular files (symlinks and special files are left
// out), reusing prev's digests for files whose size and mtime did not
// change. It stops with errTooBig once the folder passes lim.
func Scan(dir string, prev Manifest, lim Limits) (Manifest, error) {
	out := Manifest{}
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != dir && os.IsNotExist(err) {
				return nil // removed while walking
			}
			return err
		}
		if !d.Type().IsRegular() || skipped(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		e := entryOf(info)
		total += e.Size
		if lim.MaxFiles > 0 && len(out) >= lim.MaxFiles || lim.MaxBytes > 0 && total > lim.MaxBytes {
			return &TooBigError{Files: len(out) + 1, Bytes: total, Limits: lim}
		}
		if old, ok := prev[rel]; ok && old.Size == e.Size && old.ModTime == e.ModTime && old.SHA256 != "" {
			e.SHA256 = old.SHA256
		} else if e.SHA256, err = hashFile(p); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		out[rel] = e
		return nil
	})
	return out, err
}

func entryOf(info fs.FileInfo) Entry {
	mode := 0o644
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 != 0 {
		mode = 0o755
	}
	return Entry{Size: info.Size(), ModTime: info.ModTime().UnixNano(), Mode: mode}
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Delta is how a folder moved from one manifest to the next.
type Delta struct {
	Written []string // added or changed (content or mode)
	Removed []string
}

func (d Delta) Empty() bool { return len(d.Written) == 0 && len(d.Removed) == 0 }

// Compare lists what changed from old to cur.
func Compare(old, cur Manifest) Delta {
	var d Delta
	for p, e := range cur {
		if o, ok := old[p]; !ok || o.SHA256 != e.SHA256 || o.Mode != e.Mode {
			d.Written = append(d.Written, p)
		}
	}
	for p := range old {
		if _, ok := cur[p]; !ok {
			d.Removed = append(d.Removed, p)
		}
	}
	sort.Strings(d.Written)
	sort.Strings(d.Removed)
	return d
}

// Unchanged reports whether the folder's file at rel is still the one e
// recorded (absent when e is nil): size and mtime first, the digest when
// those moved.
func Unchanged(dir, rel string, e *Entry) bool {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if e == nil {
		return os.IsNotExist(err)
	}
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	cur := entryOf(info)
	if cur.Size != e.Size || cur.Mode != e.Mode {
		return false
	}
	if cur.ModTime == e.ModTime {
		return true
	}
	sum, err := hashFile(p)
	return err == nil && sum == e.SHA256
}

func loadManifest(path string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m := Manifest{}
	return m, json.Unmarshal(raw, &m)
}

func saveManifest(path string, m Manifest) error {
	return writeJSON(path, m)
}

// writeJSON writes v to path through a temporary file and a rename.
func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
