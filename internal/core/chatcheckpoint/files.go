// Package chatcheckpoint saves the files seen just before a desktop prompt.
// Snapshots are scoped to the actual working directory, including a task's
// worktree or a subdirectory of a repository.
package chatcheckpoint

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	maxBytes = 128 << 20
	maxFiles = 30000
)

type file struct {
	mode fs.FileMode
	data []byte
}
type tree map[string]file

type Store struct{ Home, Dir string }

func key(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func (s Store) base() string {
	return filepath.Join(s.Home, "chat-checkpoints", key(filepath.Clean(s.Dir)))
}
func (s Store) path(id string) string { return filepath.Join(s.base(), key(id)) }

func safe(name string) bool {
	if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(strings.TrimRight(part, " ."), ".git") || strings.Contains(part, ":") {
			return false
		}
	}
	return true
}

var tooLarge = errors.New("目录超过快照上限（3 万个文件或 128 MiB）")

func (s Store) read(ctx context.Context, git bool) (tree, error) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := tree{}
	left := int64(maxBytes)
	add := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !safe(name) {
			return fmt.Errorf("不支持的文件路径 %q", name)
		}
		nameOS := filepath.FromSlash(name)
		info, err := root.Lstat(nameOS)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if _, seen := files[name]; seen {
			return nil
		}
		if info.Size() > left || len(files) >= maxFiles {
			return tooLarge
		}
		f, err := root.Open(nameOS)
		if err != nil {
			return err
		}
		defer f.Close()
		b := make([]byte, info.Size())
		_, err = io.ReadFull(f, b)
		if err != nil {
			return err
		}
		if later, err := f.Stat(); err != nil || later.Size() != info.Size() || later.ModTime() != info.ModTime() {
			return errors.New("读取期间文件发生变化")
		}
		left -= int64(len(b))
		files[name] = file{info.Mode().Perm(), b}
		return nil
	}
	if git {
		list, err := s.git(ctx, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
		if err != nil {
			return nil, err
		}
		for _, name := range strings.Split(string(list), "\x00") {
			if name == "" || strings.HasSuffix(name, "/") {
				continue
			}
			if err := add(name); err != nil {
				return nil, err
			}
		}
	} else {
		err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name != "." {
					switch d.Name() {
					case ".git", ".hg", ".svn", "node_modules", ".venv", "__pycache__":
						return fs.SkipDir
					}
					if _, err := root.Lstat(filepath.Join(name, ".git")); err == nil {
						return fs.SkipDir
					}
				}
				return ctx.Err()
			}
			if d.Type().IsRegular() {
				return add(name)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func archive(path string, files tree) error {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, f := range files {
		h := zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(f.mode)
		w, err := z.CreateHeader(&h)
		if err != nil {
			return err
		}
		if _, err = w.Write(f.data); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return fsutil.WriteFile(path, buf.Bytes(), 0600)
}

func unarchive(path string) (tree, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	files := tree{}
	left := int64(maxBytes)
	for _, item := range z.File {
		if !safe(item.Name) || !item.Mode().IsRegular() {
			return nil, errors.New("快照中的路径无效")
		}
		if len(files) >= maxFiles || item.UncompressedSize64 > uint64(left) {
			return nil, tooLarge
		}
		f, err := item.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, left+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		left -= int64(len(b))
		if left < 0 {
			return nil, tooLarge
		}
		files[item.Name] = file{item.Mode().Perm(), b}
	}
	return files, nil
}

func (s Store) isGit() bool {
	for d := filepath.Clean(s.Dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

func (s Store) Capture(ctx context.Context, id string) error {
	if id == "" || !filepath.IsAbs(s.Dir) || !filepath.IsAbs(s.Home) || filepath.Dir(s.Dir) == s.Dir {
		return errors.New("无效的快照目录")
	}
	if rel, err := filepath.Rel(s.Dir, s.Home); err == nil && filepath.IsLocal(rel) {
		return errors.New("工作区包含 Alcove 数据目录")
	}
	git := s.isGit()
	files, err := s.read(ctx, git)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	path := s.path(id)
	if git {
		ignored, err := s.git(ctx, nil, "ls-files", "-z", "--others", "--ignored", "--directory", "--exclude-standard", "--", ".")
		if err != nil {
			return err
		}
		meta := gitMetadata{Ignored: map[string]bool{}, Modes: map[string]fs.FileMode{}}
		for _, p := range strings.Split(string(ignored), "\x00") {
			if p != "" {
				meta.Ignored[strings.TrimSuffix(p, "/")] = true
			}
		}
		for name, f := range files {
			meta.Modes[name] = f.mode
		}
		meta.OID, err = s.saveGit(ctx, id, files)
		if err != nil {
			return err
		}
		err = fsutil.WriteJSON(path+".ref", meta, 0600)
		if err != nil {
			return err
		}
	} else if err := archive(path+".zip", files); err != nil {
		return err
	}
	s.prune(ctx)
	return nil
}

func (s Store) Available(id string) bool {
	if id == "" {
		return false
	}
	ext := ".zip"
	if s.isGit() {
		ext = ".ref"
	}
	fi, err := os.Lstat(s.path(id) + ext)
	return err == nil && fi.Mode().IsRegular()
}

// Retire only checkpoints we published. Recovery copies are kept separately.
func (s Store) prune(ctx context.Context) {
	entries, _ := os.ReadDir(s.base())
	type record struct {
		name string
		at   time.Time
	}
	var list []record
	for _, e := range entries {
		if len(e.Name()) != 68 || !(strings.HasSuffix(e.Name(), ".ref") || strings.HasSuffix(e.Name(), ".zip")) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			list = append(list, record{e.Name(), fi.ModTime()})
		}
	}
	slices.SortFunc(list, func(a, b record) int { return b.at.Compare(a.at) })
	for _, r := range list[min(30, len(list)):] {
		path := filepath.Join(s.base(), r.name)
		if strings.HasSuffix(r.name, ".ref") {
			var meta gitMetadata
			err := fsutil.ReadJSON(path, &meta)
			if err != nil || !validOID(meta.OID) || !validOID(r.name[:64]) {
				continue
			}
			if _, err = s.git(ctx, nil, "update-ref", "--no-deref", "-d", refPrefix+r.name[:64], meta.OID); err != nil {
				continue
			}
		}
		_ = os.Remove(path)
	}
}
