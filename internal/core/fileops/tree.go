package fileops

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ReadDir reads dir's children without artificial item count caps: folders
// first, natural numeric sorting within each group. ".git" is always omitted;
// other dotfiles are included when showDotfiles is true.
func ReadDir(dir string, showDotfiles bool) ([]os.DirEntry, error) {
	all, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	keep := make([]os.DirEntry, 0, len(all))
	for _, e := range all {
		name := e.Name()
		if name == ".git" {
			continue
		}
		if !showDotfiles && strings.HasPrefix(name, ".") {
			continue
		}
		keep = append(keep, e)
	}
	sort.SliceStable(keep, func(i, j int) bool {
		di, dj := keep[i].IsDir(), keep[j].IsDir()
		if di != dj {
			return di
		}
		return CompareFileNames(keep[i].Name(), keep[j].Name()) < 0
	})
	return keep, nil
}

// CompareFileNames compares two filenames using natural numeric collation
// (e.g. "file2" < "file10", case-insensitive) with deterministic tie-breaking,
// matching Orca's file-name-sort.
func CompareFileNames(a, b string) int {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	ia, ib := 0, 0
	for ia < len(la) && ib < len(lb) {
		ca, cb := la[ia], lb[ib]
		if isDigit(ca) && isDigit(cb) {
			ea, eb := ia, ib
			for ea < len(la) && isDigit(la[ea]) {
				ea++
			}
			for eb < len(lb) && isDigit(lb[eb]) {
				eb++
			}
			na := strings.TrimLeft(la[ia:ea], "0")
			nb := strings.TrimLeft(lb[ib:eb], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			ia, ib = ea, eb
			continue
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if len(la) != len(lb) {
		if len(la) < len(lb) {
			return -1
		}
		return 1
	}
	// Deterministic tie-breaker for "2" vs "02" or case differences.
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// ValidateEntryName validates a single file or directory name (no separators,
// no "." or "..", no control/invalid Windows characters).
func ValidateEntryName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("名称不能为空")
	}
	if name == "." || name == ".." {
		return errors.New("名称不能为 . 或 ..")
	}
	if strings.ContainsAny(name, `/\`) {
		return errors.New("名称不能包含路径分隔符")
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return errors.New("名称包含无效字符")
		}
	}
	if runtime.GOOS == "windows" {
		if strings.ContainsAny(name, `<>:"|?*`) {
			return errors.New("名称包含 Windows 不允许的字符")
		}
	}
	return nil
}

// CreateFile creates a new empty file inside dir, failing if it already exists.
func CreateFile(dir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if err := ValidateEntryName(name); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("「%s」已存在", name)
		}
		return "", err
	}
	if cerr := f.Close(); cerr != nil {
		return "", cerr
	}
	return dst, nil
}

// CreateDir creates a new directory inside dir, failing if it already exists.
func CreateDir(dir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if err := ValidateEntryName(name); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	if err := os.Mkdir(dst, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("「%s」已存在", name)
		}
		return "", err
	}
	return dst, nil
}

// Rename renames oldPath to newName within the same parent directory.
// Handles case-only renames on case-insensitive filesystems (macOS/Windows).
func Rename(oldPath, newName string) (string, error) {
	newName = strings.TrimSpace(newName)
	if err := ValidateEntryName(newName); err != nil {
		return "", err
	}
	oldPath = filepath.Clean(oldPath)
	dir := filepath.Dir(oldPath)
	newPath := filepath.Join(dir, newName)
	if oldPath == newPath {
		return newPath, nil
	}
	caseOnly := strings.EqualFold(filepath.Base(oldPath), newName)
	if !caseOnly {
		if _, err := os.Lstat(newPath); err == nil {
			return "", fmt.Errorf("「%s」已存在", newName)
		}
	}
	if caseOnly && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
		// Two-step rename avoids no-op on case-insensitive APFS/NTFS.
		tmp := filepath.Join(dir, fmt.Sprintf(".alcove-rename-%d-%s", os.Getpid(), newName))
		if err := os.Rename(oldPath, tmp); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, newPath); err != nil {
			_ = os.Rename(tmp, oldPath)
			return "", err
		}
		return newPath, nil
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return "", err
	}
	return newPath, nil
}

// Duplicate copies srcPath alongside itself using Orca's naming scheme:
// "<stem> copy<ext>", "<stem> copy 2<ext>", ... (dotfiles keep their whole stem).
func Duplicate(srcPath string) (string, error) {
	srcPath = filepath.Clean(srcPath)
	info, err := os.Lstat(srcPath)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(srcPath)
	base := filepath.Base(srcPath)
	dst := nextCopyPath(dir, base, info.IsDir())
	if err := copyEntry(srcPath, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func nextCopyPath(dir, base string, isDir bool) string {
	stem, ext := splitStemExt(base, isDir)
	for i := 1; i <= 1000; i++ {
		var name string
		if i == 1 {
			name = stem + " copy" + ext
		} else {
			name = stem + " copy " + strconv.Itoa(i) + ext
		}
		cand := filepath.Join(dir, name)
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s copy %d%s", stem, os.Getpid(), ext))
}

func splitStemExt(base string, isDir bool) (stem, ext string) {
	if isDir {
		return base, ""
	}
	// Dotfiles without another dot keep the full name as stem (e.g. ".env" -> ".env copy").
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return base, ""
	}
	return base[:dot], base[dot:]
}

// CopyToDir copies srcPath (file or directory) into dstDir. If a target with
// the same name exists in dstDir, it disambiguates with "<stem> copy<ext>".
func CopyToDir(srcPath, dstDir string) (string, error) {
	srcPath = filepath.Clean(srcPath)
	dstDir = filepath.Clean(dstDir)
	info, err := os.Lstat(srcPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() && (dstDir == srcPath || isSubpath(srcPath, dstDir)) {
		return "", errors.New("不能把文件夹复制到它自己里面")
	}
	dst := filepath.Join(dstDir, filepath.Base(srcPath))
	if _, err := os.Lstat(dst); err == nil {
		dst = nextCopyPath(dstDir, filepath.Base(srcPath), info.IsDir())
	}
	if err := copyEntry(srcPath, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// MoveToDir moves srcPath into dstDir, refusing to overwrite existing entries
// or move a directory into itself/a descendant.
func MoveToDir(srcPath, dstDir string) (string, error) {
	srcPath = filepath.Clean(srcPath)
	dstDir = filepath.Clean(dstDir)
	info, err := os.Lstat(srcPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() && (dstDir == srcPath || isSubpath(srcPath, dstDir)) {
		return "", errors.New("不能把文件夹移动到它自己里面")
	}
	dst := filepath.Join(dstDir, filepath.Base(srcPath))
	if dst == srcPath {
		return dst, nil
	}
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("目标文件夹里已有「%s」", filepath.Base(srcPath))
	}
	if err := os.Rename(srcPath, dst); err != nil {
		// Cross-device fallback: copy then remove.
		if cerr := copyEntry(srcPath, dst); cerr != nil {
			return "", err
		}
		if rerr := os.RemoveAll(srcPath); rerr != nil {
			return dst, rerr
		}
	}
	return dst, nil
}

func copyEntry(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyEntry(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, in)
	if closeErr := out.Close(); cerr == nil {
		cerr = closeErr
	}
	if cerr != nil {
		_ = os.Remove(dst)
		return cerr
	}
	return nil
}

// TrashRecord holds what is needed to restore a trashed file or directory.
type TrashRecord struct {
	OrigPath    string
	TrashedPath string // non-empty when moved to a known Trash path (e.g. ~/.Trash)
	BackupPath  string // temp copy of a trashed directory when TrashedPath is unknown
	Snapshot    []byte // fallback content snapshot for regular files when TrashedPath is unknown
	Mode        fs.FileMode
	HasSnapshot bool
}

const (
	maxUndoSnapshotBytes = 10 << 20 // 10 MiB fallback snapshot cap
	maxUndoDirEntries    = 200
)

// Trash moves path into the OS Trash (or via trashFn when provided) and returns
// a TrashRecord that can restore the item on Undo.
func Trash(path string, trashFn func(string) error) (*TrashRecord, error) {
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	rec := &TrashRecord{
		OrigPath: path,
		Mode:     info.Mode().Perm(),
	}

	// Capture a fallback backup before calling an opaque OS Trash API so undo
	// works reliably on both macOS and Windows for files and small directories.
	if info.Mode().IsRegular() && info.Size() <= maxUndoSnapshotBytes {
		if data, rerr := os.ReadFile(path); rerr == nil {
			rec.Snapshot = data
			rec.HasSnapshot = true
		}
	} else if info.IsDir() && trashFn != nil {
		if backupDir, ok := snapshotSmallDir(path); ok {
			rec.BackupPath = backupDir
		}
	}

	if trashFn != nil {
		if err := trashFn(path); err != nil {
			rec.Cleanup()
			return nil, err
		}
		return rec, nil
	}

	if runtime.GOOS == "darwin" {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			trashDir := filepath.Join(home, ".Trash")
			if st, serr := os.Stat(trashDir); serr == nil && st.IsDir() {
				dst := uniqueTrashPath(trashDir, filepath.Base(path))
				if rerr := os.Rename(path, dst); rerr == nil {
					rec.TrashedPath = dst
					return rec, nil
				}
			}
		}
	}

	rec.Cleanup()
	return nil, errors.New("当前环境不支持移到废纸篓")
}

// snapshotSmallDir copies dir into a temp directory if its size and file count
// stay within undo backup limits.
func snapshotSmallDir(dir string) (string, bool) {
	var totalBytes int64
	entries := 0
	tooBig := false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		entries++
		if entries > maxUndoDirEntries {
			tooBig = true
			return fs.SkipAll
		}
		if !d.IsDir() {
			if info, ierr := d.Info(); ierr == nil {
				totalBytes += info.Size()
				if totalBytes > maxUndoSnapshotBytes {
					tooBig = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if tooBig {
		return "", false
	}
	tmp, err := os.MkdirTemp("", "alcove-undo-*")
	if err != nil {
		return "", false
	}
	dst := filepath.Join(tmp, "item")
	if err := copyEntry(dir, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return "", false
	}
	return dst, true
}

func uniqueTrashPath(trashDir, base string) string {
	dst := filepath.Join(trashDir, base)
	if _, err := os.Lstat(dst); os.IsNotExist(err) {
		return dst
	}
	stem, ext := splitStemExt(base, false)
	for i := 2; i <= 1000; i++ {
		cand := filepath.Join(trashDir, fmt.Sprintf("%s %d%s", stem, i, ext))
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return filepath.Join(trashDir, fmt.Sprintf("%s-%d%s", stem, os.Getpid(), ext))
}

// Restore puts a previously trashed file or directory back to OrigPath.
func (r *TrashRecord) Restore() error {
	if r == nil || r.OrigPath == "" {
		return errors.New("没有可撤销的删除记录")
	}
	if _, err := os.Lstat(r.OrigPath); err == nil {
		return fmt.Errorf("原位置已有「%s」，无法覆盖还原", filepath.Base(r.OrigPath))
	}
	if err := os.MkdirAll(filepath.Dir(r.OrigPath), 0o755); err != nil {
		return err
	}
	if r.TrashedPath != "" {
		if err := os.Rename(r.TrashedPath, r.OrigPath); err == nil {
			r.TrashedPath = ""
			r.Cleanup()
			return nil
		}
	}
	if r.BackupPath != "" {
		if err := copyEntry(r.BackupPath, r.OrigPath); err == nil {
			r.Cleanup()
			return nil
		}
	}
	if r.HasSnapshot {
		mode := r.Mode
		if mode == 0 {
			mode = 0o644
		}
		r.Cleanup()
		return os.WriteFile(r.OrigPath, r.Snapshot, mode)
	}
	return errors.New("无法从废纸篓还原此项目")
}

// Cleanup removes any temporary undo staging directory once undo expires.
func (r *TrashRecord) Cleanup() {
	if r == nil || r.BackupPath == "" {
		return
	}
	_ = os.RemoveAll(filepath.Dir(r.BackupPath))
	r.BackupPath = ""
}

// CanRestore reports whether Restore can put this item back.
func (r *TrashRecord) CanRestore() bool {
	return r != nil && (r.TrashedPath != "" || r.BackupPath != "" || r.HasSnapshot)
}

func withinRoot(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	rc := filepath.Clean(root)
	pc := filepath.Clean(p)
	rel, err := filepath.Rel(rc, pc)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func isSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
