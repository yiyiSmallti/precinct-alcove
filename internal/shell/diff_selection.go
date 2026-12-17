package shell

import (
	"sort"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
)

// A draft may outlive a reload. Its row coordinates never do.
func (d *diffState) clearDiffSelection() {
	d.selFile, d.selFrom, d.selTo, d.selOld = "", 0, 0, false
	if d.browser != nil {
		d.browser.selectionErr = ""
		d.browser.chosen.Clear()
	}
}

// The persisted quote must be contiguous on the chosen side. Walk the
// displayed rows at submission time: folds can change after the selection
// and a hidden range cannot be represented by Comment.From/To.
func (v *diffBrowser) quote(d *diffState) []string {
	if d.selFrom < 1 || d.selTo < d.selFrom {
		return nil
	}
	for i, f := range v.index.Files {
		if f.Path != d.selFile {
			continue
		}
		part := &v.parts[i]
		p := part.data
		if part.collapsed || p == nil || p.err != "" {
			return nil
		}
		var out []string
		next := d.selFrom
		for _, r := range v.rows[part.start+1:] {
			if r.file != i {
				break
			}
			if r.kind != diffContext && r.kind != diffChange {
				continue
			}
			n, lines, sign := r.b, p.cur.lines, "+"
			if d.selOld {
				n, lines, sign = r.a, p.old.lines, "-"
				if r.kind == diffContext && n >= next && n <= d.selTo {
					// In inline mode the user sees only the modified side, even
					// when the whitespace filter paired two different strings.
					if !v.prefs.Split && lines[n-1] != p.cur.lines[r.b-1] {
						return nil
					}
					if !p.removed(n) {
						sign = " "
					}
				}
			}
			if n < next {
				continue
			}
			if n != next || n > len(lines) || len(lines[n-1]) > diffLineBytes {
				return nil
			}
			out = append(out, sign+lines[n-1])
			if n == d.selTo {
				return out
			}
			next++
		}
		return nil
	}
	return nil
}

// Use exact edits, independent of the reader's fold and whitespace options.
func (p *diffContent) removed(n int) bool {
	i := sort.Search(len(p.exact), func(i int) bool { return p.exact[i].OldEnd >= n })
	return i < len(p.exact) && p.exact[i].OldStart < n
}

func (p *diffContent) matchesReview(cm review.Comment) bool {
	for k, line := range cm.Lines {
		n := cm.From + k
		if n < 1 || line == "" {
			return false
		}
		lines := p.cur.lines
		switch line[0] {
		case '-':
			if !p.removed(n) {
				return false
			}
			lines = p.old.lines
		case ' ':
			if p.removed(n) {
				return false
			}
			lines = p.old.lines
		}
		if n > len(lines) || line[1:] != lines[n-1] {
			return false
		}
	}
	return true
}
