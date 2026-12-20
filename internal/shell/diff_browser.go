package shell

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type diffBrowser struct {
	index                    *worktree.Viewer
	parts                    []diffPart
	prefs                    diffPrefs
	prefErr, openErr         string
	selectionErr             string
	list, tree               ui.ListState
	scroll                   ui.ScrollState
	chosen                   ui.Selection[diffRow]
	rows                     []diffRow
	jumps                    []int
	dirty                    bool
	width                    float32
	current                  diffRow
	target, direction, focus int
	inflight                 int
	query                    string
	unseen                   bool
	folders, excluded        map[string]bool
	reviewOpen               bool
}

func (s *Shell) newDiffBrowser(index *worktree.Viewer, at string) *diffBrowser {
	v := &diffBrowser{index: index, parts: make([]diffPart, len(index.Files)), dirty: true, folders: map[string]bool{}, excluded: map[string]bool{}}
	if err := s.diffSave.read(s.diffPrefsPath(), &v.prefs); err != nil {
		v.prefErr = tx("无法读取显示偏好：") + err.Error()
	}
	for i, f := range index.Files {
		if f.Path == at {
			v.target = i
		}
	}
	// Have the requested file ready when the overlay opens. The other
	// sections are requested as the virtual list brings them into view.
	if len(v.parts) > 0 && !v.deferred(v.target) {
		p := &v.parts[v.target]
		p.data = loadDiffContent(index, v.target, false, v.prefs.Encoding)
		p.large = p.data == nil
	}
	v.rebuild()
	return v
}

func (v *diffBrowser) deferred(i int) bool {
	f := v.index.Files[i]
	return v.parts[i].large || f.Added+f.Removed > autoDiffLines
}

func (v *diffBrowser) activePath() string {
	first, _ := v.list.Visible()
	if first >= 0 && first < len(v.rows) {
		return v.index.Files[v.rows[first].file].Path
	}
	return ""
}

func (v *diffBrowser) rebuild() {
	if !v.dirty {
		return
	}
	v.dirty = false
	v.rows = make([]diffRow, 0, len(v.rows))
	v.jumps = nil
	v.width = 0
	for i := range v.parts {
		p := &v.parts[i]
		p.start = len(v.rows)
		v.rows = append(v.rows, diffRow{file: i, kind: diffHeader})
		rows, jumps := p.rows(i, v.prefs)
		for _, n := range jumps {
			v.jumps = append(v.jumps, len(v.rows)+n)
		}
		v.rows = append(v.rows, rows...)
		if p.data != nil && !p.collapsed {
			v.width = max(v.width, float32(max(p.data.old.width, p.data.cur.width))*7.5+128)
		}
	}
}

// prefsChanged lays the files out again once prefs are no longer prev.
func (v *diffBrowser) prefsChanged(prev diffPrefs) {
	if prev == v.prefs {
		return
	}
	v.dirty = true
	v.chosen.Clear()
	for i := range v.parts {
		p := &v.parts[i]
		if prev.Fold != v.prefs.Fold || prev.Spaces != v.prefs.Spaces {
			p.open = nil
		}
		if prev.Encoding != v.prefs.Encoding && p.data != nil && p.data.foreign {
			p.data, p.open = nil, nil
		}
	}
	v.prefErr = ""
}

func (s *Shell) loadDiffPart(d *diffState, v *diffBrowser, i int, force bool) {
	p := &v.parts[i]
	if p.loading || p.collapsed || p.data != nil && !force || !force && (v.deferred(i) || v.inflight >= 3) {
		return
	}
	p.loading = true
	v.inflight++
	enc := v.prefs.Encoding
	go func() {
		data := loadDiffContent(v.index, i, force, enc)
		s.post(func() {
			if s.diff != d || d.browser != v {
				return
			}
			p.loading = false
			v.inflight--
			if v.prefs.Encoding != enc {
				return // read again as it is drawn
			}
			p.data, p.large = data, data == nil
			v.dirty = true
			v.markReviews(d.comments)
		})
	}()
}

// Step through change blocks in file order. Do not skip an unloaded
// section; land there first and finish the jump when its read completes.
func (v *diffBrowser) step(dir int) {
	if len(v.rows) == 0 {
		return
	}
	first, last := v.list.Visible()
	pos := min(max(first, 0), len(v.rows)-1)
	if v.current.kind == diffChange && first >= 0 && first < len(v.rows) && last >= first {
		if n := slices.Index(v.rows[first:min(len(v.rows), last+1)], v.current); n >= 0 {
			pos = first + n
		}
	}
	start := v.rows[pos].file
	for k := 0; k <= len(v.parts); k++ {
		i := (start + k*dir + len(v.parts)) % len(v.parts)
		p := &v.parts[i]
		if p.collapsed {
			continue
		}
		if p.data == nil && !(k == 0 && v.deferred(i)) {
			v.target, v.direction = i, dir
			return
		}
		low, _ := slices.BinarySearch(v.jumps, p.start)
		for j := low; j < len(v.jumps) && v.rows[v.jumps[j]].file == i; j++ {
			n := v.jumps[j]
			if k == 0 && (dir > 0 && n <= pos || dir < 0 && n >= pos) {
				continue
			}
			if dir < 0 && j+1 < len(v.jumps) && v.rows[v.jumps[j+1]].file == i && (k != 0 || v.jumps[j+1] < pos) {
				continue
			}
			v.focus = -1
			v.current = v.rows[n]
			v.list.ScrollTo(n, ui.Center)
			v.scroll.X = 0
			return
		}
	}
}

func (s *Shell) syncDiffList(d *diffState, v *diffBrowser) {
	// When a short last file is targeted, the preceding placeholders can
	// still fit above it. Keep the target visible as those rows fill in.
	first, last := v.list.Visible()
	if v.dirty && v.target < 0 && v.focus >= 0 && v.focus < len(v.parts) {
		if at := v.parts[v.focus].start; at >= first && at <= last {
			v.target = v.focus
		}
	}
	v.rebuild()
	if i := v.target; i >= 0 && i < len(v.parts) {
		p := &v.parts[i]
		v.focus = i
		v.list.ScrollTo(p.start, ui.Start)
		v.scroll.X = 0
		v.current = diffRow{}
		if p.data == nil {
			s.loadDiffPart(d, v, i, false)
			if v.direction != 0 && !v.deferred(i) && !p.collapsed {
				return
			}
		} else if v.direction != 0 {
			at, _ := slices.BinarySearch(v.jumps, p.start)
			if v.direction < 0 {
				for at+1 < len(v.jumps) && v.rows[v.jumps[at+1]].file == i {
					at++
				}
			}
			if at < len(v.jumps) && v.rows[v.jumps[at]].file == i {
				n := v.jumps[at]
				v.current = v.rows[n]
				v.list.ScrollTo(n, ui.Center)
			}
		}
		v.target, v.direction = -1, 0
	}
	for j := max(0, first); j <= last && j < len(v.rows); j++ {
		r := v.rows[j]
		p := &v.parts[r.file]
		if p.data == nil {
			s.loadDiffPart(d, v, r.file, false)
		} else if !p.manual && !p.collapsed && p.data.err == "" && r.kind != diffHeader {
			p.viewed = true
		}
	}
}

// A selected replacement belongs to the side the reader started on.
// Old and new often have overlapping line numbers.
func (v *diffBrowser) selectLines(d *diffState, old bool) {
	if v.chosen.Len() == 0 {
		return
	}
	first, last, file := 0, 0, -1
	for row := range v.chosen.All() {
		if row.kind != diffContext && row.kind != diffChange {
			continue
		}
		if file >= 0 && row.file != file {
			d.clearDiffSelection()
			v.selectionErr = tx("请选择同一文件中的代码")
			return
		}
		file = row.file
		if v.chosen.Len() == 1 {
			if row.b == 0 {
				old = true
			} else if row.a == 0 {
				old = false
			}
		}
		n := row.b
		if old {
			n = row.a
		}
		if n == 0 {
			continue
		}
		if first == 0 || n < first {
			first = n
		}
		last = max(n, last)
	}
	if first == 0 {
		return
	}
	v.selectionErr = ""
	name := v.index.Files[file].Path
	if first == last && !v.list.DragSelecting() {
		if old != d.selOld {
			d.selFile = ""
		}
		pickLine(d, name, first)
	} else {
		d.selFile, d.selFrom, d.selTo = name, first, last
	}
	d.selOld = old
}

// An unloaded file has no evidence that a sent comment was handled.
func (v *diffBrowser) markReviews(cs []review.Comment) {
	for j := range cs {
		cm := &cs[j]
		if !cm.Sent() {
			continue
		}
		cm.Resolved = true
		for i, f := range v.index.Files {
			if cm.File != f.Path {
				continue
			}
			p := v.parts[i].data
			cm.Resolved = false
			if p == nil || p.err != "" {
				break
			}
			cm.Resolved = !p.matchesReview(*cm)
			break
		}
	}
}
