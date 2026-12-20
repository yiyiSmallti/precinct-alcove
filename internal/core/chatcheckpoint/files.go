// Package chatcheckpoint saves the files seen just before a desktop prompt.
// Snapshots are scoped to the actual working directory, including a task's
// worktree or a subdirectory of a repository.
//
// In a git work tree the contents are objects of that repository, held by a
// hidden ref; elsewhere they are content-addressed files in Alcove's data.
// Either way a file whose size, mode and time have not moved since the last
// snapshot is not read again.
package chatcheckpoint

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	maxFiles           = 50000
	maxGitBytes        = 1 << 30
	maxFolderBytes     = 256 << 20 // these are copied into Alcove's data
	maxFolderDiskBytes = 2 << 30   // all snapshots of a folder together
	maxFileBytes       = 50 << 20  // one file left out of a snapshot

	// Pruning goes from pruneAt down to keep, so it does not run every time.
	keep, pruneAt  = 50, 60
	keepRecoveries = 10

	// After this many failures in a row a folder is left alone for a while:
	// the capture stands in front of the user's message.
	failLimit = 2
	failPause = 5 * time.Minute
)

var errTooLarge = errors.New("目录太大，没有保存文件快照")
var errPaused = errors.New("最近几次快照都没有完成，暂停几分钟后再试")

// file is one regular file. Time tells whether it moved since it was read;
// it is not part of what a snapshot restores.
type file struct {
	Mode fs.FileMode `json:"m"`
	Size int64       `json:"s"`
	Time int64       `json:"t,omitempty"`
	Hash string      `json:"h,omitempty"`
}

type tree map[string]file

// manifest is one snapshot. Files is empty for a git one, whose names and
// contents are Commit's tree.
type manifest struct {
	Commit string                 `json:"commit,omitempty"`
	Modes  map[string]fs.FileMode `json:"modes,omitempty"`
	Files  tree                   `json:"files,omitempty"`
	// Skipped are the paths, folders included, that the snapshot does not
	// hold though something was there: ignored files, links, other
	// repositories, files over maxFileBytes. Restoring never deletes what
	// is there now.
	Skipped map[string]bool `json:"skipped,omitempty"`
	// Large are the files over maxFileBytes that were left out; restoring
	// them is never offered.
	Large []string `json:"large,omitempty"`
}

func (m manifest) skipped(name string) bool {
	for name != "." {
		if m.Skipped[name] || slices.Contains(m.Large, name) {
			return true
		}
		name = filepath.ToSlash(filepath.Dir(filepath.FromSlash(name)))
	}
	return false
}

// Store is the snapshots of one working directory, Dir, kept under Home.
type Store struct{ Home, Dir string }

func key(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func (s Store) base() string {
	return filepath.Join(s.Home, "chat-checkpoints", key(filepath.Clean(s.Dir)))
}
func (s Store) manifest(id string) string { return filepath.Join(s.base(), key(id)+".json") }
func (s Store) note(id string) string     { return filepath.Join(s.base(), key(id)+".note") }
func (s Store) cache() string             { return filepath.Join(s.base(), "stat-cache.json") }
func (s Store) blob(hash string) string {
	return filepath.Join(s.base(), "blobs", hash[:2], hash)
}

// dirState serializes the work on one directory.
type dirState struct {
	sync.Mutex
	fails int
	last  time.Time
}

var states sync.Map // base -> *dirState

func (s Store) state() *dirState {
	v, _ := states.LoadOrStore(s.base(), &dirState{})
	return v.(*dirState)
}

func safe(name string) bool {
	if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, "\\\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(strings.TrimRight(part, " ."), ".git") {
			return false
		}
	}
	return true
}

// list finds the regular files of Dir without reading them.
func (s Store) list(ctx context.Context, root *os.Root, git bool) (tree, map[string]bool, error) {
	files, skipped, _, err := s.listLarge(ctx, root, git)
	return files, skipped, err
}

// listLarge is list with the names of files left out because they are over
// maxFileBytes.
func (s Store) listLarge(ctx context.Context, root *os.Root, git bool) (tree, map[string]bool, []string, error) {
	files, skipped := tree{}, map[string]bool{}
	var large []string
	left := int64(maxFolderBytes)
	if git {
		left = maxGitBytes
	}
	add := func(name string, info fs.FileInfo, skipLarge bool) error {
		if !info.Mode().IsRegular() || !safe(name) {
			skipped[name] = true
			return nil
		}
		if _, seen := files[name]; seen {
			return nil
		}
		if skipLarge && info.Size() > maxFileBytes {
			skipped[name] = true
			large = append(large, name)
			return nil
		}
		if left -= info.Size(); left < 0 || len(files) >= maxFiles {
			return errTooLarge
		}
		files[name] = file{Mode: info.Mode().Perm(), Size: info.Size(), Time: info.ModTime().UnixNano()}
		return nil
	}
	if !git {
		err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				if name == "." {
					return nil
				}
				switch d.Name() {
				case ".git", ".hg", ".svn", "node_modules", ".venv", "__pycache__":
					skipped[name] = true
					return fs.SkipDir
				}
				if _, err := root.Lstat(filepath.Join(filepath.FromSlash(name), ".git")); err == nil {
					skipped[name] = true
					return fs.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			return add(name, info, true)
		})
		return files, skipped, large, err
	}
	out, err := s.git(ctx, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil, nil, nil, err
	}
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name == "" {
			continue
		}
		if strings.HasSuffix(name, "/") { // a repository inside this one
			skipped[strings.TrimSuffix(name, "/")] = true
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			// Deleted but still in the index, or under what is now a link.
			if !errors.Is(err, fs.ErrNotExist) {
				skipped[name] = true
			}
			continue
		}
		skipLarge := false
		if info.Mode().IsRegular() && safe(name) && info.Size() > maxFileBytes {
			// Unchanged tracked files are already in the repository; only
			// untracked or changed large files would add bytes to it.
			clean, err := s.gitTrackedClean(ctx, name)
			if err != nil {
				return nil, nil, nil, err
			}
			skipLarge = !clean
		}
		if err := add(name, info, skipLarge); err != nil {
			return nil, nil, nil, err
		}
	}
	return files, skipped, large, nil
}

// gitTrackedClean reports whether name is tracked and has no changes from
// the index or HEAD.
func (s Store) gitTrackedClean(ctx context.Context, name string) (bool, error) {
	literal := ":(literal)" + name
	out, err := s.git(ctx, nil, "ls-files", "-z", "--cached", "--", literal)
	if err != nil {
		return false, err
	}
	if len(out) == 0 {
		return false, nil
	}
	out, err = s.git(ctx, nil, "status", "--porcelain=v1", "--untracked-files=no", "--", literal)
	if err != nil {
		return false, err
	}
	return len(out) == 0, nil
}

// scan lists Dir with each file's hash. With save, the contents of files it
// had to read are stored as well.
func (s Store) scan(ctx context.Context, git, save bool) (tree, map[string]bool, error) {
	files, skipped, _, err := s.scanLarge(ctx, git, save)
	return files, skipped, err
}

// scanLarge is scan with the names of files left out for their size.
func (s Store) scanLarge(ctx context.Context, git, save bool) (tree, map[string]bool, []string, error) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, nil, nil, err
	}
	defer root.Close()
	started := time.Now()
	files, skipped, large, err := s.listLarge(ctx, root, git)
	if err != nil {
		return nil, nil, nil, err
	}
	var cache tree
	if fsutil.ReadJSON(s.cache(), &cache) != nil {
		cache = nil
	}
	var fresh []string
	for name, f := range files {
		old, ok := cache[name]
		if ok && old.Size == f.Size && old.Time == f.Time && old.Mode == f.Mode && s.kept(git, old.Hash) {
			f.Hash = old.Hash
			files[name] = f
			continue
		}
		fresh = append(fresh, name)
	}
	slices.Sort(fresh)
	if len(fresh) > 0 {
		var hashes []string
		if git {
			hashes, err = s.hashGit(ctx, fresh, save)
		} else {
			hashes, err = s.hashFolder(ctx, root, fresh, save)
		}
		for i, hash := range hashes {
			name := fresh[i]
			f := files[name]
			info, statErr := root.Lstat(filepath.FromSlash(name))
			if statErr != nil || !info.Mode().IsRegular() || info.Size() != f.Size || info.ModTime().UnixNano() != f.Time {
				if err == nil {
					err = errors.New("读取期间文件发生变化")
				}
				continue
			}
			f.Hash = hash
			files[name] = f
		}
	}
	// What was read stays read when time ran out: the next message goes on
	// from there. A file touched just now may be written again without its
	// time moving, so it is read again.
	if save && len(fresh) > 0 {
		next := tree{}
		for name, f := range files {
			if f.Hash != "" && f.Time < started.Add(-2*time.Second).UnixNano() {
				next[name] = f
			}
		}
		_ = fsutil.WriteJSON(s.cache(), next, 0600)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	return files, skipped, large, nil
}

// kept is whether a cached hash still has its contents. Git's are checked
// all at once when the tree is written.
func (s Store) kept(git bool, hash string) bool {
	if git {
		return validOID(hash)
	}
	if len(hash) != 64 || !validOID(hash) {
		return false
	}
	_, err := os.Lstat(s.blob(hash))
	return err == nil
}

func (s Store) hashFolder(ctx context.Context, root *os.Root, names []string, save bool) ([]string, error) {
	var out []string
	one := func(name string) (string, error) {
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return "", err
		}
		defer f.Close()
		h := sha256.New()
		if !save {
			_, err = io.Copy(h, f)
			return hex.EncodeToString(h.Sum(nil)), err
		}
		dir := filepath.Join(s.base(), "blobs")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		tmp, err := os.CreateTemp(dir, "new-")
		if err != nil {
			return "", err
		}
		defer os.Remove(tmp.Name())
		_, err = io.Copy(io.MultiWriter(h, tmp), f)
		if err = errors.Join(err, tmp.Close()); err != nil {
			return "", err
		}
		hash := hex.EncodeToString(h.Sum(nil))
		if s.kept(false, hash) {
			return hash, nil
		}
		if err := os.MkdirAll(filepath.Dir(s.blob(hash)), 0700); err != nil {
			return "", err
		}
		return hash, os.Rename(tmp.Name(), s.blob(hash))
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		hash, err := one(name)
		if err != nil {
			return out, err
		}
		out = append(out, hash)
	}
	return out, nil
}

// within is whether path is dir or inside it, whichever way either is spelled.
func within(dir, path string) bool {
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	for p := path; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			path = filepath.Join(real, strings.TrimPrefix(path, p))
			break
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// isGit is whether a repository tracks Dir. A folder a repository above it
// ignores (a scratch folder, a home kept in git) is an ordinary one.
func (s Store) isGit() bool {
	for d := filepath.Clean(s.Dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); !errors.Is(err, fs.ErrNotExist) {
			if d == filepath.Clean(s.Dir) {
				return true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := s.git(ctx, nil, "check-ignore", "-q", "--", s.Dir)
			return err != nil
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

// Capture saves the files as they are now under id. When it cannot, Why
// says so later.
func (s Store) Capture(ctx context.Context, id string) error {
	if id == "" || !filepath.IsAbs(s.Dir) || !filepath.IsAbs(s.Home) || filepath.Dir(s.Dir) == s.Dir {
		return errors.New("无效的快照目录")
	}
	st := s.state()
	st.Lock()
	defer st.Unlock()
	err := errPaused
	if st.fails < failLimit || time.Since(st.last) > failPause {
		err = s.capture(ctx, id)
		if ctx.Err() != nil {
			err = errors.New("目录读取超时，没有保存文件快照")
		}
		if err == nil {
			st.fails = 0
			return nil
		}
		st.fails, st.last = st.fails+1, time.Now()
	}
	_ = fsutil.WriteFile(s.note(id), []byte(err.Error()), 0600)
	return err
}

func (s Store) capture(ctx context.Context, id string) error {
	if within(s.Dir, s.Home) {
		return errors.New("工作目录包含 Alcove 的数据目录，不保存文件快照")
	}
	git := s.isGit()
	files, skipped, large, err := s.scanLarge(ctx, git, true)
	if err != nil {
		return err
	}
	slices.Sort(large)
	m := manifest{Files: files, Skipped: skipped, Large: large}
	if git {
		if m, err = s.saveGit(ctx, id, files, skipped); err != nil {
			// The cache may name objects the repository no longer has.
			if ctx.Err() == nil {
				_ = os.Remove(s.cache())
			}
			return err
		}
		m.Large = large
	}
	if err := fsutil.WriteJSON(s.manifest(id), m, 0600); err != nil {
		return err
	}
	s.prune(ctx)
	return nil
}

// Available is whether id has a snapshot to restore.
func (s Store) Available(id string) bool {
	if id == "" {
		return false
	}
	fi, err := os.Lstat(s.manifest(id))
	return err == nil && fi.Mode().IsRegular()
}

// Why says why id has no snapshot; "" when nothing is known.
func (s Store) Why(id string) string {
	b, err := os.ReadFile(s.note(id))
	if err != nil {
		return ""
	}
	return string(b)
}

// prune retires the oldest snapshots, and the contents only they held.
// blobBytes is what the stored contents take on disk.
func (s Store) blobBytes() (n int64) {
	_ = filepath.WalkDir(filepath.Join(s.base(), "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func (s Store) prune(ctx context.Context) {
	entries, _ := os.ReadDir(s.base())
	type record struct {
		name string
		at   time.Time
	}
	var list []record
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if !validOID(strings.TrimSuffix(e.Name(), ext)) || ext != ".json" && ext != ".note" {
			continue
		}
		if fi, err := e.Info(); err == nil {
			list = append(list, record{e.Name(), fi.ModTime()})
		}
	}
	if len(list) == 0 {
		return
	}
	slices.SortFunc(list, func(a, b record) int { return b.at.Compare(a.at) })
	remove := map[string]bool{}
	if len(list) > pruneAt {
		for _, r := range list[keep:] {
			remove[r.name] = true
		}
	}
	if over := !s.isGit() && s.blobBytes() > maxFolderDiskBytes; !over && len(remove) == 0 {
		return
	} else if over {
		// Folder snapshots also share a disk budget. Drop the oldest until
		// the rest fit, always keeping the newest.
		type snap struct {
			name string
			m    manifest
		}
		used := func(snaps []snap) int64 {
			seen := map[string]bool{}
			var total int64
			for _, sn := range snaps {
				if fi, err := os.Stat(filepath.Join(s.base(), sn.name)); err == nil {
					total += fi.Size()
				}
				for _, f := range sn.m.Files {
					if seen[f.Hash] {
						continue
					}
					seen[f.Hash] = true
					if fi, err := os.Stat(s.blob(f.Hash)); err == nil {
						total += fi.Size()
					} else if f.Size > 0 {
						total += f.Size
					}
				}
			}
			return total
		}
		var snaps []snap
		for _, r := range list {
			if remove[r.name] || !strings.HasSuffix(r.name, ".json") {
				continue
			}
			var m manifest
			if fsutil.ReadJSON(filepath.Join(s.base(), r.name), &m) == nil {
				snaps = append(snaps, snap{r.name, m})
			}
		}
		for len(snaps) > 1 && used(snaps) > maxFolderDiskBytes {
			old := snaps[len(snaps)-1]
			snaps = snaps[:len(snaps)-1]
			remove[old.name] = true
			remove[strings.TrimSuffix(old.name, ".json")+".note"] = true
		}
	}
	for _, r := range list {
		if !remove[r.name] {
			continue
		}
		path := filepath.Join(s.base(), r.name)
		var m manifest
		if strings.HasSuffix(r.name, ".json") && fsutil.ReadJSON(path, &m) == nil && m.Commit != "" {
			if _, err := s.git(ctx, nil, "update-ref", "--no-deref", "-d", refPrefix+strings.TrimSuffix(r.name, ".json"), m.Commit); err != nil {
				continue // tried again next time
			}
		}
		_ = os.Remove(path)
	}
	used := map[string]bool{}
	for _, r := range list {
		if !strings.HasSuffix(r.name, ".json") {
			continue
		}
		path := filepath.Join(s.base(), r.name)
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		var m manifest
		if fsutil.ReadJSON(path, &m) != nil {
			return // not known what it needs
		}
		for _, f := range m.Files {
			used[f.Hash] = true
		}
	}
	_ = filepath.WalkDir(filepath.Join(s.base(), "blobs"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !used[d.Name()] {
			_ = os.Remove(path)
		}
		return nil
	})
}

// Clear forgets every snapshot of Dir, for when Dir itself goes or is gone:
// repo is a folder still in the repository that holds their refs. The copies
// made before a restore stay.
func (s Store) Clear(ctx context.Context, repo string) {
	st := s.state()
	st.Lock()
	defer st.Unlock()
	entries, err := os.ReadDir(s.base())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == recoveryDir {
			continue
		}
		path := filepath.Join(s.base(), e.Name())
		var m manifest
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && validOID(id) && fsutil.ReadJSON(path, &m) == nil && m.Commit != "" {
			_, _ = Store{s.Home, repo}.git(ctx, nil, "update-ref", "--no-deref", "-d", refPrefix+id, m.Commit)
		}
		_ = os.RemoveAll(path)
	}
	_ = os.Remove(s.base()) // only when nothing is left in it
}

// copyFile writes src's contents to a new file at dst in root.
func copyFile(root *os.Root, src io.Reader, dst string, mode fs.FileMode) (err error) {
	tmp := filepath.Join(filepath.Dir(dst), ".alcove-"+rand.Text())
	w, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	_, err = io.Copy(w, src)
	if err == nil {
		err = w.Chmod(mode)
	}
	if err == nil {
		err = w.Sync()
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, dst)
}
