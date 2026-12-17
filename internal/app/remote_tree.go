package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The files and Git history of a workspace here, for the window of another
// desktop (mesh/tree.go). Everything stays inside the workspace's folder, or
// the task's own checkout: a path is relative to it, a link is followed only
// while it leads inside, and Git's own data is never reached. A read-only
// device reads what is not hidden and changes nothing; organization folders
// are not served, as on a phone.

// treeState keeps the changes another device may still take back.
type treeState struct {
	mu   sync.Mutex
	undo map[string]*treeUndo
}

type treeUndo struct {
	device string
	ch     fileops.Change
	timer  *time.Timer
}

const treeUndoFor = 10 * time.Minute

func treeErr(code int, msg string) error { return &jsonrpc.Error{Code: code, Message: msg} }

func (a *App) handleTree(ctx context.Context, peer mesh.TrustedPeer, method string, raw json.RawMessage) (any, bool, error) {
	if method != mesh.MethodTreeRead && method != mesh.MethodTreeWrite {
		return nil, false, nil
	}
	write := method == mesh.MethodTreeWrite
	if peer.Role != mesh.RoleFull && (write || peer.Role != mesh.RoleReadOnly) {
		return nil, true, errMobileRole
	}
	var r mesh.TreeRequest
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, true, treeErr(jsonrpc.CodeInvalidParams, err.Error())
	}
	t, err := a.openTree(r, peer.Role == mesh.RoleFull)
	if err != nil {
		return nil, true, err
	}
	var out *mesh.TreeResponse
	if write {
		out, err = a.treeWrite(peer.DeviceID, t, r)
	} else {
		out, err = t.read(ctx, r)
	}
	return out, true, treeError(err)
}

// treeError gives the errors a window tells apart their codes.
func treeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fileops.ErrChanged):
		return treeErr(mesh.CodeTreeChanged, err.Error())
	case errors.Is(err, fs.ErrNotExist):
		return treeErr(mesh.CodeTreeGone, "文件已不在了")
	}
	return err
}

// tree is a workspace's folder as one request reaches it.
type tree struct {
	dir  string // as the workspace names it
	root *fileops.Root
	full bool // the device may see hidden items
}

func (a *App) openTree(r mesh.TreeRequest, full bool) (*tree, error) {
	w, err := a.Workspaces.Find(r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if w.OwnerName() != workspace.Personal {
		return nil, errors.New("只支持个人项目")
	}
	dir := w.Dir
	if r.TaskID != "" {
		t, ok := a.Tasks.Get(w.ID, r.TaskID)
		if !ok {
			return nil, errors.New("任务已不存在")
		}
		if t.Worktree != nil {
			dir = t.Worktree.Dir()
		}
	}
	root, err := fileops.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &tree{dir: filepath.Clean(dir), root: root, full: full}, nil
}

// treePath reports whether p is a path a device may name: relative, with
// slashes, never up and out, and without what Windows reads as a drive or a
// stream. "" is the folder itself.
func treePath(p string) bool {
	if p == "" {
		return true
	}
	if strings.ContainsAny(p, "\\:\x00\r\n") || strings.HasPrefix(p, "/") {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return filepath.IsLocal(filepath.FromSlash(p))
}

// hidden reports whether p has an item whose name starts with a dot.
func hidden(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, ".") {
			return true
		}
	}
	return false
}

// abs is where p is, refused when the device may not name it.
func (t *tree) abs(p string) (string, error) {
	if !treePath(p) || !t.full && hidden(p) {
		return "", fileops.ErrOutside
	}
	return filepath.Join(t.dir, filepath.FromSlash(p)), nil
}

// inside is where the item at p really is, refused when that is outside,
// in Git's data, or (through a link) somewhere the device may not see.
func (t *tree) inside(p string) (real, rel string, err error) {
	abs, err := t.abs(p)
	if err != nil {
		return "", "", err
	}
	real, rel, err = t.root.Inside(abs)
	if err != nil {
		return "", "", err
	}
	if rel = filepath.ToSlash(rel); rel == "." {
		rel = ""
	}
	if !t.shows(rel) {
		return "", "", fileops.ErrOutside
	}
	return real, rel, nil
}

// rel is p from the folder, with slashes.
func (t *tree) rel(p string) string {
	r, err := filepath.Rel(t.dir, p)
	if err != nil || r == "." {
		return ""
	}
	return filepath.ToSlash(r)
}

// shows reports whether the device sees the item at rel.
func (t *tree) shows(rel string) bool {
	if rel == "" {
		return true
	}
	for _, s := range strings.Split(rel, "/") {
		if strings.EqualFold(s, ".git") || !t.full && strings.HasPrefix(s, ".") {
			return false
		}
	}
	return true
}

func (t *tree) read(ctx context.Context, r mesh.TreeRequest) (*mesh.TreeResponse, error) {
	switch r.Op {
	case mesh.TreeList:
		return t.list(r.Path)
	case mesh.TreeFile:
		return t.file(r)
	case mesh.TreeSearch:
		return t.search(ctx, r)
	case mesh.TreeFiles:
		files, cut, err := fileops.ListWorkspaceFiles(ctx, t.dir)
		kept := files[:0]
		for _, f := range files {
			if t.shows(f) {
				kept = append(kept, f)
			}
		}
		return &mesh.TreeResponse{Files: kept, Cut: cut}, err
	case mesh.TreeStatus:
		m, err := fileops.ReadGitStatus(ctx, t.dir)
		if err != nil {
			return nil, err
		}
		d := m.Data()
		d.Keep(t.shows)
		return &mesh.TreeResponse{Status: d}, nil
	case mesh.TreeHistory:
		opts := githistory.HistoryOptions{}
		if r.History != nil {
			opts = *r.History
		}
		opts.Limit = min(max(opts.Limit, 1), 200)
		res, err := githistory.LoadHistory(ctx, t.dir, opts)
		if err != nil {
			return nil, err
		}
		return &mesh.TreeResponse{History: &mesh.TreeHistoryPage{HistoryResult: res, Operation: githistory.InProgressOperation(ctx, t.dir)}}, nil
	case mesh.TreeRefs:
		refs, err := githistory.ListRefs(ctx, t.dir, r.Query)
		return &mesh.TreeResponse{Refs: refs}, err
	case mesh.TreeCommit:
		d, err := githistory.LoadCommitDiff(ctx, t.dir, r.Query)
		if err != nil {
			return nil, err
		}
		if !t.full {
			kept := d.Files[:0]
			for _, f := range d.Files {
				if t.shows(f.Path) && (f.OldPath == "" || t.shows(f.OldPath)) {
					kept = append(kept, f)
				}
			}
			d.Files = kept
		}
		return &mesh.TreeResponse{Commit: d}, nil
	case mesh.TreeBlame:
		real, _, err := t.inside(r.Path)
		if err != nil {
			return nil, err
		}
		b := githistory.BlameFile(ctx, real)
		return &mesh.TreeResponse{Blame: &b}, nil
	}
	return nil, treeErr(jsonrpc.CodeMethodNotFound, "unsupported tree op "+r.Op)
}

// list is a folder's entries, folders first; a link is shown, not opened.
func (t *tree) list(p string) (*mesh.TreeResponse, error) {
	real, rel, err := t.inside(p)
	if err != nil {
		return nil, err
	}
	// Read through a handle on the folder above, so that a link put in the
	// way meanwhile cannot lead out.
	at, name := filepath.Dir(real), filepath.Base(real)
	if rel == "" {
		at, name = real, "."
	}
	root, err := os.OpenRoot(at)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := &mesh.TreeResponse{Entries: []mesh.TreeEntry{}}
	for _, d := range items {
		if !t.shows(d.Name()) {
			continue
		}
		e := mesh.TreeEntry{Name: d.Name(), Dir: d.IsDir(), Link: d.Type()&fs.ModeSymlink != 0}
		if e.Link {
			// A link shows as what it leads to, when that is inside.
			if r, _, err := t.root.Inside(filepath.Join(real, d.Name())); err == nil {
				if info, err := os.Stat(r); err == nil {
					e.Dir = info.IsDir()
				}
			}
		}
		out.Entries = append(out.Entries, e)
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out, nil
}

// file is a piece of a file, from Offset, or Same when the caller has it.
func (t *tree) file(r mesh.TreeRequest) (*mesh.TreeResponse, error) {
	real, _, err := t.inside(r.Path)
	if err != nil {
		return nil, err
	}
	data, err := t.root.ReadFile(real, mesh.MaxTreeFile)
	if err != nil {
		return nil, err
	}
	sum := fileops.Sum(data)
	out := &mesh.TreeResponse{Sum: sum, Size: int64(len(data))}
	if r.Have == sum {
		out.Same = true
		return out, nil
	}
	if r.Offset < 0 || r.Offset > int64(len(data)) {
		return nil, treeErr(jsonrpc.CodeInvalidParams, "offset")
	}
	out.Data = data[r.Offset:min(int64(len(data)), r.Offset+mesh.TreePiece)]
	return out, nil
}

func (t *tree) search(ctx context.Context, r mesh.TreeRequest) (*mesh.TreeResponse, error) {
	if r.Search == nil || strings.TrimSpace(r.Search.Query) == "" {
		return nil, treeErr(jsonrpc.CodeInvalidParams, "query")
	}
	opts := *r.Search
	if !treePath(opts.Within) || !t.full && hidden(opts.Within) {
		return nil, fileops.ErrOutside
	}
	opts.Root = t.dir
	opts.MaxResults = min(max(opts.MaxResults, 1), 2000)
	res, err := fileops.Search(ctx, opts)
	if err != nil {
		return nil, err
	}
	kept := res.Files[:0]
	res.Total = 0
	for _, f := range res.Files {
		if !t.shows(f.RelPath) {
			continue
		}
		f.Path = ""
		res.Total += len(f.Matches)
		kept = append(kept, f)
	}
	res.Files = kept
	return &mesh.TreeResponse{Search: &res}, nil
}

func (a *App) treeWrite(device string, t *tree, r mesh.TreeRequest) (*mesh.TreeResponse, error) {
	switch r.Op {
	case mesh.TreeUndo, mesh.TreeForget:
		return &mesh.TreeResponse{}, a.trees.settle(device, r.Token, r.Op == mesh.TreeUndo)
	}
	abs, err := t.abs(r.Path)
	if err != nil {
		return nil, err
	}
	var ch fileops.Change
	switch r.Op {
	case mesh.TreeSave:
		if len(r.Data) > fileops.MaxWriteBytes {
			return nil, fileops.ErrTooLarge
		}
		if err := t.root.WriteFile(abs, r.Data, r.Base, r.Force); err != nil {
			return nil, err
		}
		return &mesh.TreeResponse{Sum: fileops.Sum(r.Data), Path: r.Path}, nil
	case mesh.TreeNewFile:
		ch, err = t.root.CreateFile(abs, r.Name)
	case mesh.TreeNewFolder:
		ch, err = t.root.CreateDir(abs, r.Name)
	case mesh.TreeRename:
		ch, err = t.root.Rename(abs, r.Name)
	case mesh.TreeMove, mesh.TreeCopy:
		var to string
		if to, err = t.abs(r.To); err != nil {
			return nil, err
		}
		if r.Op == mesh.TreeMove {
			ch, err = t.root.Move(abs, to)
		} else {
			ch, err = t.root.Copy(abs, to, a.trashItem)
		}
	case mesh.TreeTrash:
		if r.Path == "" {
			return nil, errors.New("不能删除工作区文件夹本身")
		}
		ch, err = t.root.Trash(abs, a.trashItem)
	default:
		return nil, treeErr(jsonrpc.CodeMethodNotFound, "unsupported tree op "+r.Op)
	}
	if err != nil {
		return nil, err
	}
	return &mesh.TreeResponse{Path: t.rel(ch.Path), Undo: a.trees.keep(device, ch)}, nil
}

// trashItem puts path in the system's trash.
func (a *App) trashItem(path string) error {
	if a.TrashItem != nil {
		return a.TrashItem(path)
	}
	return a.moveToTrash(path)
}

// keep holds ch's undo for device a while; "" when it has none.
func (s *treeState) keep(device string, ch fileops.Change) string {
	if ch.Undo == nil {
		if ch.Forget != nil {
			ch.Forget()
		}
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.undo == nil {
		s.undo = map[string]*treeUndo{}
	}
	if len(s.undo) >= 64 {
		if ch.Forget != nil {
			ch.Forget()
		}
		return ""
	}
	token := shortRandHex(16)
	u := &treeUndo{device: device, ch: ch}
	u.timer = time.AfterFunc(treeUndoFor, func() { _ = s.settle(device, token, false) })
	s.undo[token] = u
	return token
}

// settle takes back the change token names, or forgets it.
func (s *treeState) settle(device, token string, undo bool) error {
	s.mu.Lock()
	u := s.undo[token]
	if u == nil || u.device != device {
		s.mu.Unlock()
		if undo {
			return errors.New("这一步已经不能撤销了")
		}
		return nil
	}
	delete(s.undo, token)
	s.mu.Unlock()
	u.timer.Stop()
	var err error
	if undo {
		err = u.ch.Undo()
	}
	if u.ch.Forget != nil {
		u.ch.Forget()
	}
	return err
}
