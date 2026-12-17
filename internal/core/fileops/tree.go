package fileops

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Entry is one row of a folder as the file tree shows it.
type Entry struct {
	Name string
	// Dir is whether the entry opens as a folder: a directory, or a link to
	// one.
	Dir  bool
	Link bool
}

// ReadDir reads all of dir's children, however many there are: folders
// first, then by name with numbers in order. ".git" is left out; other names
// starting with a dot are given too, and the tree decides whether to show
// them.
func ReadDir(dir string) ([]Entry, error) {
	all, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	keep := make([]Entry, 0, len(all))
	for _, e := range all {
		if strings.EqualFold(e.Name(), ".git") {
			continue
		}
		n := Entry{Name: e.Name(), Dir: e.IsDir(), Link: e.Type()&os.ModeSymlink != 0}
		if n.Link {
			if info, err := os.Stat(filepath.Join(dir, n.Name)); err == nil {
				n.Dir = info.IsDir()
			}
		}
		keep = append(keep, n)
	}
	lower := make(map[string]string, len(keep))
	for _, e := range keep {
		lower[e.Name] = strings.ToLower(e.Name)
	}
	slices.SortStableFunc(keep, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return compareFolded(lower[a.Name], lower[b.Name], a.Name, b.Name)
	})
	return keep, nil
}

// CompareFileNames orders two file names ignoring case and with numbers by
// their value, so "file2" is before "file10"; names that are the same then
// go by their bytes, so the order is always the same.
func CompareFileNames(a, b string) int {
	return compareFolded(strings.ToLower(a), strings.ToLower(b), a, b)
}

func compareFolded(la, lb, a, b string) int {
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
				return sign(len(na) - len(nb))
			}
			if na != nb {
				return strings.Compare(na, nb)
			}
			ia, ib = ea, eb
			continue
		}
		if ca != cb {
			return sign(int(ca) - int(cb))
		}
		ia++
		ib++
	}
	if d := (len(la) - ia) - (len(lb) - ib); d != 0 {
		return sign(d)
	}
	return strings.Compare(a, b)
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// windowsDevices are the names Windows keeps for devices, with any extension.
var windowsDevices = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// ValidateEntryName reports why name cannot name a new file or folder.
func ValidateEntryName(name string) error { return validateEntryName(runtime.GOOS, name) }

func validateEntryName(goos, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("名称不能为空")
	}
	if name == "." || name == ".." {
		return errors.New("名称不能是 . 或 ..")
	}
	if strings.ContainsAny(name, `/\`) {
		return errors.New("名称里不能有 / 或 \\")
	}
	if strings.EqualFold(name, ".git") {
		return errors.New("不能用 .git 这个名字，它是 Git 的数据")
	}
	if len(name) > 255 {
		return errors.New("名称太长了")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("名称里有不能用的字符")
		}
	}
	if goos == "windows" {
		if strings.ContainsAny(name, `<>:"|?*`) {
			return errors.New("Windows 的文件名不能有 < > : \" | ? *")
		}
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return errors.New("Windows 的文件名不能以点或空格结尾")
		}
		stem, _, _ := strings.Cut(strings.ToLower(name), ".")
		if windowsDevices[strings.TrimSpace(stem)] {
			return errors.New("这是 Windows 保留的名字")
		}
	}
	return nil
}

// ErrOutside is returned for anything that would change a file outside the
// workspace, including by way of a symlink.
var ErrOutside = errors.New("这一项不在工作区文件夹里（可能是指向外面的链接），不能改动")

// Root is the folder all changes must stay in.
type Root struct {
	dir  string // as the caller names it
	real string // with links resolved
	ops  Ops    // makes the changes instead, on another device (Over)
}

// OpenRoot prepares dir for changes within it.
func OpenRoot(dir string) (*Root, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("没有可用的工作区文件夹")
	}
	dir = filepath.Clean(dir)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	return &Root{dir: dir, real: resolved}, nil
}

// resolve returns where path really is, its own last link unfollowed, and
// refuses one that is not below the root or is Git's own data.
func (r *Root) resolve(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", ErrOutside
	}
	path = filepath.Clean(path)
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	p := filepath.Join(parent, filepath.Base(path))
	if !isSubpath(r.real, p) {
		return "", ErrOutside
	}
	return p, r.notGit(p)
}

// resolveDir returns where the folder dir really is, all links followed; the
// root itself is fine.
func (r *Root) resolveDir(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", ErrOutside
	}
	p, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return "", err
	}
	if p != r.real && !isSubpath(r.real, p) {
		return "", ErrOutside
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("目标不是文件夹")
	}
	return p, r.notGit(p)
}

func (r *Root) notGit(p string) error {
	rel, err := filepath.Rel(r.real, p)
	if err != nil {
		return ErrOutside
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") {
			return errors.New("不能改动 .git 里的内容")
		}
	}
	return nil
}

// Writable reports why dir cannot be changed, or nil.
func (r *Root) Writable(dir string) error {
	_, err := r.resolveDir(dir)
	return err
}

// Change is a change made to the tree and how to take it back.
type Change struct {
	// Path is where the item is now, as the caller names its folder.
	Path string
	// Undo takes the change back; it never overwrites anything, and refuses
	// when the item changed since. It is nil when it cannot be undone.
	Undo func() error
	// Forget drops what Undo keeps on disk.
	Forget func()
}

// CreateFile makes an empty file in dir.
func (r *Root) CreateFile(dir, name string) (Change, error) { return r.create(dir, name, false) }

// CreateDir makes a folder in dir.
func (r *Root) CreateDir(dir, name string) (Change, error) { return r.create(dir, name, true) }

func (r *Root) create(dir, name string, folder bool) (Change, error) {
	if r.ops != nil && folder {
		return r.ops.CreateDir(dir, name)
	} else if r.ops != nil {
		return r.ops.CreateFile(dir, name)
	}
	name = strings.TrimSpace(name)
	if err := ValidateEntryName(name); err != nil {
		return Change{}, err
	}
	real, err := r.resolveDir(dir)
	if err != nil {
		return Change{}, err
	}
	dst := filepath.Join(real, name)
	if folder {
		err = os.Mkdir(dst, 0o755)
	} else {
		var f *os.File
		if f, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); err == nil {
			err = f.Close()
		}
	}
	if err != nil {
		return Change{}, existsErr(err, name)
	}
	made, err := os.Lstat(dst)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: filepath.Join(dir, name), Undo: func() error {
		info, err := os.Lstat(dst)
		if err != nil {
			return err
		}
		if !os.SameFile(made, info) || !folder && info.Size() != 0 {
			return fmt.Errorf("「%s」已经有内容了，没有撤销", name)
		}
		// os.Remove takes away only an empty folder.
		if err := os.Remove(dst); err != nil {
			return fmt.Errorf("「%s」里已经有内容了，没有撤销", name)
		}
		return nil
	}}, nil
}

func existsErr(err error, name string) error {
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("这里已经有「%s」了", name)
	}
	return err
}

// Rename gives the item at path another name in the same folder. It never
// replaces another item.
func (r *Root) Rename(path, name string) (Change, error) {
	if r.ops != nil {
		return r.ops.Rename(path, name)
	}
	name = strings.TrimSpace(name)
	if err := ValidateEntryName(name); err != nil {
		return Change{}, err
	}
	src, err := r.resolve(path)
	if err != nil {
		return Change{}, err
	}
	dst := filepath.Join(filepath.Dir(src), name)
	return r.relocate(src, dst, filepath.Join(filepath.Dir(path), name))
}

// Move puts the item at path in the folder dir under the same name. It never
// replaces another item.
func (r *Root) Move(path, dir string) (Change, error) {
	if r.ops != nil {
		return r.ops.Move(path, dir)
	}
	src, err := r.resolve(path)
	if err != nil {
		return Change{}, err
	}
	to, err := r.resolveDir(dir)
	if err != nil {
		return Change{}, err
	}
	if to == src || isSubpath(src, to) {
		return Change{}, errors.New("不能把文件夹移到它自己里面")
	}
	name := filepath.Base(src)
	return r.relocate(src, filepath.Join(to, name), filepath.Join(dir, name))
}

func (r *Root) relocate(src, dst, shown string) (Change, error) {
	was, err := os.Lstat(src)
	if err != nil {
		return Change{}, err
	}
	if src == dst {
		return Change{Path: shown}, nil
	}
	if err := rename(src, dst); err != nil {
		return Change{}, err
	}
	return Change{Path: shown, Undo: func() error {
		now, err := os.Lstat(dst)
		if err != nil {
			return err
		}
		if !os.SameFile(was, now) {
			return fmt.Errorf("「%s」已经换成别的文件了，没有撤销", filepath.Base(dst))
		}
		return rename(dst, src)
	}}, nil
}

// rename renames src to dst unless there is an item at dst; another case of
// the same name is fine on disks that ignore case.
func rename(src, dst string) error {
	if filepath.Dir(src) == filepath.Dir(dst) && strings.EqualFold(filepath.Base(src), filepath.Base(dst)) {
		a, aerr := os.Lstat(src)
		b, berr := os.Lstat(dst)
		if aerr == nil && berr == nil && os.SameFile(a, b) {
			return os.Rename(src, dst)
		}
	}
	return renameErr(renameNoReplace(src, dst), filepath.Base(dst))
}

// renameErr says why an item could not be renamed to name.
func renameErr(err error, name string) error {
	if errors.Is(err, errOtherDisk) {
		return errors.New("两个文件夹不在同一个磁盘上，不能直接移动；可以先复制过去再删除")
	}
	return existsErr(err, name)
}

// renameChecked is renameNoReplace where the system has no call for it.
func renameChecked(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: os.ErrExist}
	}
	return os.Rename(src, dst)
}

// Copy copies the item at path into dir, as "名字 copy" when the name is
// taken there. Trash is what undoing it uses, so a copy edited since is not
// lost.
func (r *Root) Copy(path, dir string, trash func(string) error) (Change, error) {
	if r.ops != nil {
		return r.ops.Copy(path, dir)
	}
	src, err := r.resolve(path)
	if err != nil {
		return Change{}, err
	}
	to, err := r.resolveDir(dir)
	if err != nil {
		return Change{}, err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return Change{}, err
	}
	if info.IsDir() && (to == src || isSubpath(src, to)) {
		return Change{}, errors.New("不能把文件夹复制到它自己里面")
	}
	name := filepath.Base(src)
	if _, err := os.Lstat(filepath.Join(to, name)); err == nil {
		if name, err = nextCopyName(to, name, info.IsDir()); err != nil {
			return Change{}, err
		}
	}
	dst := filepath.Join(to, name)
	if err := copyItem(src, dst); err != nil {
		return Change{}, existsErr(err, name)
	}
	made, err := os.Lstat(dst)
	if err != nil {
		return Change{}, err
	}
	c := Change{Path: filepath.Join(dir, name)}
	if trash != nil {
		c.Undo = func() error {
			now, err := os.Lstat(dst)
			if err != nil {
				return err
			}
			if !os.SameFile(made, now) {
				return fmt.Errorf("「%s」已经换成别的文件了，没有撤销", name)
			}
			return trash(dst)
		}
	}
	return c, nil
}

func nextCopyName(dir, base string, isDir bool) (string, error) {
	stem, ext := splitStemExt(base, isDir)
	for i := 1; i <= 1000; i++ {
		name := stem + " copy"
		if i > 1 {
			name += " " + strconv.Itoa(i)
		}
		name += ext
		if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			return name, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("这个名字的副本太多了")
}

func splitStemExt(base string, isDir bool) (stem, ext string) {
	// A name whose only dot is the first (".env") has no extension.
	if dot := strings.LastIndex(base, "."); !isDir && dot > 0 {
		return base[:dot], base[dot:]
	}
	return base, ""
}

// copyItem copies a file, link or folder to dst, where there must be nothing,
// and leaves nothing behind when it fails.
func copyItem(src, dst string) error {
	if err := clone(src, dst); err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return &os.PathError{Op: "copy", Path: dst, Err: os.ErrExist}
	}
	made, err := copyEntry(src, dst)
	if err != nil && made {
		_ = os.RemoveAll(dst)
	}
	return err
}

// copyEntry copies src to dst and reports whether it made dst.
func copyEntry(src, dst string) (made bool, err error) {
	info, err := os.Lstat(src)
	if err != nil {
		return false, err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return false, err
		}
		err = os.Symlink(target, dst)
		return err == nil, err
	case info.IsDir():
		if err := os.Mkdir(dst, info.Mode().Perm()|0o700); err != nil {
			return false, err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return true, err
		}
		for _, e := range entries {
			if _, err := copyEntry(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return true, err
			}
		}
		return true, os.Chmod(dst, info.Mode().Perm())
	case !info.Mode().IsRegular():
		// Opening a pipe or a device could wait for ever.
		return false, fmt.Errorf("「%s」不是普通文件，不能复制", filepath.Base(src))
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o200)
	if err != nil {
		return false, err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, info.Mode().Perm())
	}
	return true, err
}

// isSubpath reports whether child is below parent.
func isSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
