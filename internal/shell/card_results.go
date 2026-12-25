package shell

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// A finished card's results (board.Deliverable): files listed by name with
// their type's mark, images showing a thumbnail, and a click opening them in
// the window (images, HTML, Markdown/text and PDF) or with the default app.
// Files are only resolved inside the card's project folder or a task's own
// output folder; artifacts archived for the card's tasks stand in when the
// deliverable did not name paths.

type cardResultStatus int

const (
	cardResultOK cardResultStatus = iota
	cardResultMissing
	cardResultOutside
)

type cardResultFile struct {
	Name        string
	RawPath     string // as the deliverable named it
	Path        string // resolved real path when local
	Status      cardResultStatus
	Previewable bool
	Image       bool
	ArtifactID  string
	ArtifactN   int
	Artifact    bool
	Remote      bool
	Dir         bool   // a folder: shown in its folder, not opened
	Runnable    bool   // a program, installer or script: never opened by a click
	ModTime     string // the file's modification time when listed, for the thumbnail
}

type cardResultsUI struct {
	viewer cardViewerState
	// cache holds each card's result files, worked out off the UI thread
	// and kept until the card, its tasks' folders or the window's focus
	// changes: drawing reads it alone, never the disk.
	cache    map[string]*cardResultEntry
	focusGen int // bumped when the window gains focus again
	// listed and inspected count the artifact index reads and the files
	// stat'ed or inspected, for the tests; they are only added to off the
	// UI thread.
	listed    atomic.Int64
	inspected atomic.Int64
}

type cardResultEntry struct {
	sig     string
	files   []cardResultFile
	loading bool
}

type cardViewerState struct {
	open    bool
	title   string
	key     string
	loading bool
	err     string
	view    *mygo.WebView
	url     string
}

// WindowFocused is the window gaining focus again, as when the user comes
// back from another app: a card's files may have changed meanwhile, so
// their listings are worked out anew as the cards are next drawn.
func (s *Shell) WindowFocused() {
	s.post(func() { s.cardResults.focusGen++ })
}

func (s *Shell) closeCardViewer() {
	st := &s.cardResults.viewer
	if st.view != nil {
		st.view.Destroy()
		st.view = nil
	}
	st.open = false
	st.title = ""
	st.key = ""
	st.loading = false
	st.err = ""
	st.url = ""
}

func cardIsRemote(it *app.BoardItem, local string) bool {
	return it != nil && it.Home != "" && local != "" && it.Home != local
}

func (s *Shell) cardIsRemote(it *app.BoardItem) bool {
	if it == nil {
		return false
	}
	local := ""
	if s.App != nil && s.App.Identity != nil {
		local = s.App.Identity.ID
	}
	return cardIsRemote(it, local)
}

func (s *Shell) boardCardByID(id string) (app.BoardItem, bool) {
	if id == "" {
		return app.BoardItem{}, false
	}
	for _, it := range s.boardItems() {
		if it.ID == id && it.Plugin == "" {
			return it, true
		}
	}
	return app.BoardItem{}, false
}

func (s *Shell) cardDeviceName(it *app.BoardItem) string {
	if it == nil || it.Home == "" {
		return tx("未知设备")
	}
	if s.App != nil && s.App.Identity != nil && it.Home == s.App.Identity.ID {
		return tx("本机")
	}
	if name := s.deviceName(it.Home); name != "" && name != it.Home {
		return name
	}
	return it.Home
}

// cardRootDirs are the folders a card's result files may come from: its
// project folder and each executor task's own output folder (a worktree).
func (s *Shell) cardRootDirs(it *app.BoardItem) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		abs = filepath.Clean(abs)
		if !seen[abs] {
			seen[abs] = true
			roots = append(roots, abs)
		}
	}
	addWorkspace := func(wsID string) {
		if wsID == "" {
			return
		}
		if w := s.find(wsID); w != nil {
			add(w.Dir)
			return
		}
		if v := s.views[wsID]; v != nil && v.ws.Dir != "" {
			add(v.ws.Dir)
			return
		}
		if s.App != nil && s.App.Workspaces != nil {
			if w, err := s.App.Workspaces.Find(wsID); err == nil && w != nil {
				add(w.Dir)
			}
		}
	}
	addWorkspace(it.WorkspaceID)
	for _, e := range cardSessions(it) {
		addWorkspace(e.WorkspaceID)
		if v := s.views[e.WorkspaceID]; v != nil {
			if tk := v.tasks[e.SessionID]; tk != nil {
				add(taskDir(v, tk))
			}
		}
		for _, meta := range s.index[e.WorkspaceID] {
			if meta.ID == e.SessionID && meta.Worktree != nil {
				add(meta.Worktree.Dir())
			}
		}
		if s.App != nil && s.App.Tasks != nil {
			if meta, ok := s.App.Tasks.Get(e.WorkspaceID, e.SessionID); ok && meta.Worktree != nil {
				add(meta.Worktree.Dir())
			}
		}
	}
	return roots
}

func cardPathUnderOrEqual(p, root string) bool {
	if p == root {
		return true
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func cardPathUnder(p, root string) bool { return p != root && cardPathUnderOrEqual(p, root) }

// checkCardPath resolves one candidate path already known to be under root,
// walking components without following any link out of root. A missing file
// under root reports where it would be; a link or path leaving root is
// rejected even if its target does not exist.
func checkCardPath(rootAbs, cand string) (string, cardResultStatus) {
	realRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return filepath.Clean(cand), cardResultMissing
	}
	rel, err := filepath.Rel(rootAbs, cand)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", cardResultOutside
	}
	cur := realRoot
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", cardResultOutside
		}
		next := filepath.Join(cur, part)
		if !cardPathUnderOrEqual(next, realRoot) {
			return "", cardResultOutside
		}
		info, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				return next, cardResultMissing
			}
			return next, cardResultMissing
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(next)
			if err != nil {
				return "", cardResultOutside
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(next), target)
			}
			target = filepath.Clean(target)
			if !cardPathUnderOrEqual(target, realRoot) {
				return "", cardResultOutside
			}
			resolved, err := filepath.EvalSymlinks(target)
			if err != nil {
				if os.IsNotExist(err) {
					return target, cardResultMissing
				}
				return "", cardResultOutside
			}
			if !cardPathUnderOrEqual(resolved, realRoot) {
				return "", cardResultOutside
			}
			cur = resolved
			continue
		}
		cur = next
	}
	if !cardPathUnder(cur, realRoot) {
		return "", cardResultOutside
	}
	if _, err := os.Stat(cur); err != nil {
		if os.IsNotExist(err) {
			return cur, cardResultMissing
		}
		return cur, cardResultMissing
	}
	return cur, cardResultOK
}

// resolveCardPath resolves raw against the allowed roots. Absolute paths
// outside every root, paths with a .. component and links out of a root are
// refused.
func resolveCardPath(roots []string, raw string) (string, cardResultStatus) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", cardResultOutside
	}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", cardResultOutside
		}
	}
	if len(roots) == 0 {
		return "", cardResultOutside
	}
	absInput := filepath.IsAbs(raw)
	rawPath := raw
	if !absInput && strings.ContainsRune(raw, '\\') {
		rawPath = strings.ReplaceAll(raw, "\\", "/")
	}
	var firstMissing string
	for _, root := range roots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		var cand string
		if absInput {
			cand = filepath.Clean(rawPath)
		} else {
			cand = filepath.Join(rootAbs, filepath.FromSlash(rawPath))
		}
		cand = filepath.Clean(cand)
		if !cardPathUnder(cand, rootAbs) {
			continue
		}
		real, status := checkCardPath(rootAbs, cand)
		switch status {
		case cardResultOK:
			return real, cardResultOK
		case cardResultOutside:
			return "", cardResultOutside
		case cardResultMissing:
			if firstMissing == "" {
				firstMissing = real
			}
		}
	}
	if firstMissing != "" {
		return firstMissing, cardResultMissing
	}
	return "", cardResultOutside
}

func cardPreviewableKind(k filepreview.Kind) bool {
	switch k {
	case filepreview.KindImage, filepreview.KindHTML, filepreview.KindMarkdown,
		filepreview.KindCode, filepreview.KindJSON, filepreview.KindCSV, filepreview.KindPDF:
		return true
	}
	return false
}

func cardResultName(raw string) string {
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	if name == "" || name == "." || name == "/" {
		return strings.TrimSpace(raw)
	}
	return name
}

func artifactResultName(a artifacts.Artifact) string {
	if name := strings.TrimSpace(a.OriginalFileName); name != "" {
		return cardResultName(name)
	}
	name := strings.TrimSpace(a.Title)
	if name == "" {
		name = tx("未命名成果")
	}
	if filepath.Ext(name) == "" {
		switch a.Kind {
		case artifacts.KindHTML:
			name += ".html"
		case artifacts.KindMarkdown:
			name += ".md"
		case artifacts.KindChart:
			if a.Language == artifacts.LangMermaid {
				name += ".mmd"
			} else {
				name += ".json"
			}
		}
	}
	return name
}

// cardResultQuery is what a card's result files are worked out from, read
// under the shell's lock: the card as it stands, the folders its files may
// come from and the tasks whose artifacts stand in for unnamed files.
type cardResultQuery struct {
	id      string
	updated time.Time // a card updated since is listed again: its tasks may have archived more
	remote  bool
	paths   []string
	roots   []string
	tasks   map[string]string // task id -> workspace id
	archive bool              // list the tasks' artifacts when no file is named
}

// cardResultEnded reports whether a card is done making its results: it
// delivered, or ended. A card still working lists nothing: what it made so
// far may be half of the result.
func cardResultEnded(it *app.BoardItem) bool {
	if it.Deliverable != nil {
		return true
	}
	switch it.State {
	case board.Done, board.Waiting, board.Failed, board.Cancelled:
		return true
	}
	return false
}

// cardResultQuery takes the card's query under mu.
func (s *Shell) cardResultQuery(it *app.BoardItem) (cardResultQuery, bool) {
	if it == nil || it.Plugin != "" || !cardResultEnded(it) {
		return cardResultQuery{}, false
	}
	q := cardResultQuery{id: it.ID, updated: it.UpdatedAt, remote: s.cardIsRemote(it), tasks: map[string]string{}}
	if it.Deliverable != nil {
		q.paths = it.Deliverable.Paths
	}
	if q.remote {
		return q, true
	}
	if it.ID != "" {
		q.tasks[it.ID] = it.WorkspaceID
	}
	for _, e := range cardSessions(it) {
		ws := e.WorkspaceID
		if ws == "" {
			ws = it.WorkspaceID
		}
		q.tasks[e.SessionID] = ws
	}
	q.roots = s.cardRootDirs(it)
	q.archive = len(q.paths) == 0
	return q, true
}

// cardResultSignature is what makes a card's cached files stale: its files
// and folders, the tasks whose artifacts stand in, and the window's focus,
// as a file may have changed while another app was in front. Map keys come
// out sorted, so the same card always signs the same.
func cardResultSignature(q cardResultQuery, focusGen int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d\x00%s\x00%d\x00%t\x00%t\x00", focusGen, q.id, q.updated.UnixNano(), q.remote, q.archive)
	for _, p := range q.paths {
		fmt.Fprintf(&b, "p:%s\x00", p)
	}
	for _, r := range q.roots {
		fmt.Fprintf(&b, "r:%s\x00", r)
	}
	for _, t := range slices.Sorted(maps.Keys(q.tasks)) {
		fmt.Fprintf(&b, "t:%s@%s\x00", t, q.tasks[t])
	}
	return b.String()
}

// cardResultFiles answers a card's result files from the cache, and starts
// working them out off the UI thread when the card changed since. Call it
// under mu: it reads the cache alone, never the disk. A card first seen
// draws nothing for the frame or two the reading takes; while a reading is
// on its way the card's previous files stay up rather than blinking out.
func (s *Shell) cardResultFiles(it *app.BoardItem) []cardResultFile {
	q, ok := s.cardResultQuery(it)
	if !ok {
		return nil
	}
	if s.cardResults.cache == nil {
		s.cardResults.cache = map[string]*cardResultEntry{}
	}
	sig := cardResultSignature(q, s.cardResults.focusGen)
	if e := s.cardResults.cache[q.id]; e != nil && (e.sig == sig || e.loading) {
		return e.files
	}
	e := &cardResultEntry{sig: sig, loading: true}
	if old := s.cardResults.cache[q.id]; old != nil {
		e.files = old.files
	}
	s.cardResults.cache[q.id] = e
	var store *artifacts.Store
	if s.App != nil {
		store = s.App.Artifacts
	}
	go func() {
		files := computeCardResultFiles(q, store, &s.cardResults)
		s.post(func() {
			if cur := s.cardResults.cache[q.id]; cur == e {
				e.files, e.loading = files, false
			}
		})
	}()
	return e.files
}

// computeCardResultFiles is the disk half: it resolves the named files
// inside the roots and lists the tasks' artifacts, without the shell's
// lock. The store has its own.
func computeCardResultFiles(q cardResultQuery, store *artifacts.Store, ui *cardResultsUI) []cardResultFile {
	var out []cardResultFile
	if q.remote {
		for _, raw := range q.paths {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			out = append(out, cardResultFile{Name: cardResultName(raw), RawPath: raw, Remote: true, Status: cardResultOK})
		}
		return out
	}
	for _, raw := range q.paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		ui.inspected.Add(1)
		f := cardResultFile{Name: cardResultName(raw), RawPath: raw}
		real, status := resolveCardPath(q.roots, raw)
		f.Status, f.Path = status, real
		if status == cardResultOK {
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				f.Dir = true
				// An application bundle is a folder that is a program.
				f.Runnable = cardResultRunnable(real, info)
			} else {
				meta := filepreview.Inspect(real)
				f.Previewable = cardPreviewableKind(meta.Kind)
				f.Image = meta.Kind == filepreview.KindImage
				if info, err := os.Stat(real); err == nil {
					f.Runnable = cardResultRunnable(real, info)
				}
			}
			f.ModTime = cardResultModTime(real)
		}
		out = append(out, f)
	}
	if len(q.paths) > 0 || !q.archive || store == nil {
		return out
	}
	ui.listed.Add(1)
	list, err := store.List()
	if err != nil {
		return nil
	}
	return artifactFilesOf(q.tasks, list)
}

// artifactFilesOf is the artifact half without the shell: the archived
// artifacts of the card's tasks, by task and workspace.
func artifactFilesOf(tasks map[string]string, list []artifacts.Artifact) []cardResultFile {
	var out []cardResultFile
	for _, a := range list {
		ws, ok := tasks[a.TaskID]
		if !ok {
			continue
		}
		if ws != "" && a.WorkspaceID != "" && ws != a.WorkspaceID {
			continue
		}
		n := 1
		if v, ok := a.Latest(); ok {
			n = v.Number
		}
		out = append(out, cardResultFile{
			Name:        artifactResultName(a),
			Status:      cardResultOK,
			Previewable: true,
			Artifact:    true,
			ArtifactID:  a.ID,
			ArtifactN:   n,
		})
	}
	return out
}

// cardResultRunnable reports whether opening a file with its default app
// would run it: a program, an installer or a script by extension, or any
// file with an executable bit. Such a file is only shown in its folder,
// never opened by a click, as what an AI made should not run unasked.
func cardResultRunnable(path string, info os.FileInfo) bool {
	if info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".app", ".command", ".sh", ".bash", ".zsh", ".fish", ".exe", ".bat", ".cmd", ".ps1", ".msi", ".pkg", ".dmg", ".jar",
		".desktop", ".bundle", ".workflow", ".action", ".plugin", ".scpt", ".scptd", ".applescript", ".terminal", ".tool", ".mpkg", ".fileloc", ".inetloc", ".webloc",
		".com", ".scr", ".pif", ".lnk", ".reg", ".msix", ".msp", ".psm1", ".vbs", ".vbe", ".jse", ".wsf", ".wsh", ".hta",
		".appimage", ".deb", ".rpm", ".run", ".bin":
		return true
	}
	return false
}

// cardResultModTime is a file's modification time, for the thumbnail cache.
func cardResultModTime(path string) string {
	if info, err := os.Stat(path); err == nil {
		return info.ModTime().UTC().Format(time.RFC3339Nano)
	}
	return ""
}

// cardResultsBlock lists a card's result files wherever a card is shown.
// It reads the cache only; cardResultFiles sees to the reading.
func (s *Shell) cardResultsBlock(c *ui.Context, pal *palette, it *app.BoardItem) {
	if it == nil {
		return
	}
	files := s.cardResultFiles(it)
	if len(files) == 0 {
		return
	}
	remote := s.cardIsRemote(it)
	ui.Column(c).Key("card-results:" + it.ID).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("成果")).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
		})
		if remote {
			ui.Text(c, fmt.Sprintf(tx("文件在「%s」上，这台设备不能直接打开"), s.cardDeviceName(it))).
				FontSize(11.5).TextColor(pal.subtle).LineHeight(1.45)
		}
		ui.Column(c).Gap(2).Children(func() {
			for i := range files {
				s.cardResultRow(c, pal, it, files[i], i)
			}
		})
	})
}

// cardResultOpens reports whether a click opens the file: not a folder,
// which is shown in its folder instead, nor a program or script, which is
// never run by a click.
func cardResultOpens(f cardResultFile) bool {
	return f.Status == cardResultOK && !f.Remote && !f.Dir && !f.Runnable
}

func (s *Shell) cardResultMenu(m *ui.Menu, it *app.BoardItem, f cardResultFile) {
	if f.Remote {
		return
	}
	if !f.Artifact {
		// A program, an installer or a script is only shown where it is:
		// opening it would run what the AI made.
		if cardResultOpens(f) && f.Previewable && s.OpenPath != nil && m.Item(tx("用默认应用打开")).Chosen() {
			s.openCardResultDefault(it, f)
		}
		if s.Reveal != nil && m.Item(tx("在文件夹中显示")).Chosen() {
			s.revealCardResult(it, f)
		}
		if m.Item(tx("复制路径")).Chosen() {
			s.copyCardResultPath(it, f)
		}
		return
	}
	if m.Item(tx("打开")).Chosen() {
		s.openCardResult(it, f)
	}
}

func (s *Shell) cardResultRow(c *ui.Context, pal *palette, it *app.BoardItem, f cardResultFile, i int) {
	t := c.Theme()
	key := fmt.Sprintf("result:%s:%d:%s", it.ID, i, f.Name)
	row := ui.Row(c).Key(key).Gap(8).AlignItems(ui.Center).Padding(4, 4).Radius(radM)
	if !f.Remote {
		row.Cursor(ui.CursorPointer).Focusable().Label(f.Name).Tooltip(f.RawPath)
	}
	actionTaken := false
	row.Children(func() {
		switch {
		case f.Dir:
			ui.Icon(c, icFolder).Size(18, 18).TextColor(t.Accent.Alpha(0.8)).Shrink(0)
		case f.Image && f.Status == cardResultOK && !f.Remote:
			if img := s.thumbFileAt(f.Path, f.ModTime); img != nil {
				ui.Box(c).Size(44, 44).Radius(radS).Clip().Shrink(0).Children(func() {
					ui.Image(c, img).Fit(ui.Cover).Size(44, 44)
				})
			} else {
				fileTypeIcon(c, pal, f.Path, 18)
			}
		default:
			fileTypeIcon(c, pal, f.Name, 18)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			line := ui.Text(c, f.Name).FontSize(12.5).SingleLine().Ellipsis("…")
			if !f.Remote {
				line.Tooltip(f.RawPath)
			}
			switch {
			case f.Remote:
			case f.Status == cardResultMissing:
				ui.Text(c, tx("文件已不在")).FontSize(11).TextColor(pal.subtle)
			case f.Status == cardResultOutside:
				ui.Text(c, tx("只能打开项目文件夹或任务产出目录里的文件")).FontSize(11).TextColor(t.Danger)
			case f.Runnable:
				ui.Text(c, tx("这是程序或安装包，点开就会运行；请在文件夹中查看")).FontSize(11).TextColor(pal.subtle)
			case f.Dir:
				ui.Text(c, tx("文件夹")).FontSize(11).TextColor(pal.subtle)
			}
		})
		if cardResultOpens(f) && !f.Artifact && !f.Previewable && s.OpenPath != nil {
			if smallButton(c, btnGhost, tx("用默认应用打开")).Clicked() {
				actionTaken = true
				s.openCardResultDefault(it, f)
			}
		}
		if !f.Remote && (s.Reveal != nil || s.OpenPath != nil || f.Artifact) {
			more := smallIconButton(c, pal, icMore, tx("文件操作"))
			more.PopoverMenuButton(func(m *ui.Menu) { s.cardResultMenu(m, it, f) })
			if more.Clicked() {
				actionTaken = true
			}
		}
	})
	if !f.Remote {
		row.PopoverMenu(func(m *ui.Menu) { s.cardResultMenu(m, it, f) })
	}
	if actionTaken {
		return
	}
	if row.Clicked() && !f.Remote {
		s.openCardResult(it, f)
	}
}

// cardResultRecheck resolves a listed file again as it is now, for an
// action on it: the listing is a cache, and the file may have moved, gone,
// or become a program since. A folder is shown in its folder; a program,
// installer or script is never opened, as that would run it.
func (s *Shell) cardResultRecheck(it *app.BoardItem, f cardResultFile) (abs string, status cardResultStatus, note string) {
	if f.Remote || f.Artifact {
		return "", cardResultOutside, ""
	}
	abs, status = resolveCardPath(s.cardRootDirs(it), f.RawPath)
	if status != cardResultOK {
		return abs, status, ""
	}
	info, err := os.Stat(abs)
	if err != nil {
		return abs, cardResultMissing, ""
	}
	if info.IsDir() {
		if s.Reveal != nil {
			go s.Reveal(abs)
		}
		return abs, cardResultOK, ""
	}
	if cardResultRunnable(abs, info) {
		return abs, cardResultOK, tx("这是程序或安装包，点开就会运行；请在文件夹中查看")
	}
	return abs, cardResultOK, ""
}

func (s *Shell) openCardResult(it *app.BoardItem, f cardResultFile) {
	if f.Remote {
		return
	}
	if f.Artifact {
		s.openCardArtifact(f)
		return
	}
	abs, status, note := s.cardResultRecheck(it, f)
	switch {
	case status == cardResultMissing:
		s.notice = tx("文件已不在")
		return
	case status == cardResultOutside:
		s.notice = tx("只能打开项目文件夹或任务产出目录里的文件")
		return
	case note != "":
		s.notice = note
		return
	}
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return // shown in its folder by the recheck
	}
	meta := filepreview.Inspect(abs)
	if meta.Err != "" || meta.IsDir {
		s.notice = tx("文件已不在")
		return
	}
	if !cardPreviewableKind(meta.Kind) {
		s.openDefault(abs)
		return
	}
	s.openCardPreview(f.Name, it.ID+"\x00"+f.RawPath, func(srv *filepreview.Server, dark bool) (string, error) {
		if _, err := os.Stat(abs); err != nil {
			return "", err
		}
		return s.previewPage(srv, abs, dark, false), nil
	})
}

func (s *Shell) openCardResultDefault(it *app.BoardItem, f cardResultFile) {
	if f.Remote || f.Artifact {
		return
	}
	abs, status, note := s.cardResultRecheck(it, f)
	switch {
	case status == cardResultMissing:
		s.notice = tx("文件已不在")
		return
	case status == cardResultOutside:
		s.notice = tx("只能打开项目文件夹或任务产出目录里的文件")
		return
	case note != "":
		s.notice = note
		return
	}
	s.openDefault(abs)
}

func (s *Shell) revealCardResult(it *app.BoardItem, f cardResultFile) {
	if f.Remote || f.Artifact || s.Reveal == nil {
		return
	}
	abs, status, _ := s.cardResultRecheck(it, f)
	switch status {
	case cardResultMissing:
		s.notice = tx("文件已不在")
		return
	case cardResultOutside:
		s.notice = tx("只能打开项目文件夹或任务产出目录里的文件")
		return
	}
	// A folder was revealed by the recheck already.
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		go s.Reveal(abs)
	}
}

func (s *Shell) copyCardResultPath(it *app.BoardItem, f cardResultFile) {
	if f.Remote || f.Artifact {
		return
	}
	abs, status := resolveCardPath(s.cardRootDirs(it), f.RawPath)
	switch status {
	case cardResultOutside:
		s.notice = tx("只能打开项目文件夹或任务产出目录里的文件")
		return
	}
	if abs != "" {
		s.copyText(abs)
	}
}
func (s *Shell) openCardArtifact(f cardResultFile) {
	if s.App == nil || s.App.Artifacts == nil {
		s.notice = tx("文件已不在")
		return
	}
	a, ok, err := s.App.GetArtifact(f.ArtifactID)
	if err != nil || !ok {
		s.notice = tx("文件已不在")
		return
	}
	n := f.ArtifactN
	if v, ok := a.Latest(); ok {
		n = v.Number
	}
	id := a.ID
	s.openCardPreview(f.Name, id+"\x00"+fmt.Sprint(n), func(srv *filepreview.Server, dark bool) (string, error) {
		path, err := s.App.ArtifactPreviewFile(id, n)
		if err != nil {
			return "", err
		}
		return srv.URL(path, dark), nil
	})
}

func (s *Shell) openCardPreview(title, key string, load func(*filepreview.Server, bool) (string, error)) {
	st := &s.cardResults.viewer
	s.closeCardViewer()
	st.open, st.title, st.key, st.loading = true, title, key, true
	dark := s.lastDark
	go func() {
		fail := func(msg string) {
			s.post(func() {
				if st.open && st.key == key {
					st.loading, st.err = false, msg
				}
			})
		}
		srv, err := s.ensurePreviewServer()
		if err != nil {
			fail(fmt.Sprintf(tx("无法启动本地预览服务：%s"), describe(err)))
			return
		}
		u, err := load(srv, dark)
		if err != nil {
			if os.IsNotExist(err) {
				fail(tx("文件已不在"))
			} else {
				fail(fmt.Sprintf(tx("打不开文件：%s"), describe(err)))
			}
			return
		}
		if s.NewWebView == nil {
			fail(tx("当前环境不能内嵌预览，可用默认应用打开"))
			return
		}
		view, err := s.NewWebView()
		if err != nil {
			fail(fmt.Sprintf(tx("无法创建预览窗口：%s"), describe(err)))
			return
		}
		if view == nil {
			fail(tx("当前环境不能内嵌预览，可用默认应用打开"))
			return
		}
		page := view.Page()
		page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if web(req.URL) {
				u := req.URL
				go openURL(u)
			}
			return nil
		})
		page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		if err := page.LoadURL(u); err != nil {
			view.Destroy()
			fail(fmt.Sprintf(tx("加载预览失败：%s"), describe(err)))
			return
		}
		s.post(func() {
			if !st.open || st.key != key {
				view.Destroy()
				return
			}
			if st.view != nil && st.view != view {
				st.view.Destroy()
			}
			st.view, st.url, st.loading, st.err = view, u, false, ""
		})
	}()
}

func (s *Shell) cardViewerDialog(c *ui.Context, pal *palette) {
	st := &s.cardResults.viewer
	if !st.open {
		return
	}
	t := c.Theme()
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.4)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		// A height of its own, whatever it shows: the page fills it, and a
		// loading or an error does not leave the panel a bare title bar.
		panel.Key("card-file-viewer").Width(900).MaxWidthPercent(92).Height(640).MaxHeightPercent(88).Radius(radXL).
			Background(pal.content).Border(1, pal.hairline).Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(st.title)
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, st.title).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if iconButton(c, pal, icClose, tx("关闭文件预览"), false).Clicked() {
				open = false
			}
		})
		ui.Column(c).Label(tx("文件预览")).Grow(1).Basis(0).MinHeight(0).Children(func() {
			switch {
			case st.loading:
				ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
					ui.Spinner(c)
					ui.Text(c, tx("正在打开文件…")).FontSize(12.5).TextColor(t.TextMuted)
				})
			case st.err != "":
				ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Padding(24).Children(func() {
					ui.Icon(c, icAlert).Size(22, 22).TextColor(t.TextMuted)
					ui.Text(c, st.err).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(400)
				})
			case st.view != nil:
				ui.WebView(c, st.view).Grow(1)
			}
		})
	})
	if !open {
		s.closeCardViewer()
	}
}
