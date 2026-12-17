package shell

import (
	"path/filepath"

	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// 预览标签: with the setting on, files clicked in the tree share one tab. A
// double click on the file or the tab, or editing the file, keeps it.

// glanceTab is the side column's shared tab.
type glanceTab struct {
	id   string // the tab the next file clicked takes the place of
	want string // the tab to become it once its file is there
}

func (g *glanceTab) drop(id string) {
	if g.id == id {
		g.id = ""
	}
	if g.want == id {
		g.want = ""
	}
}

// openGlance puts t, when it was asked for as the shared tab, where the last
// one was. It reports false when t is to be added after the others.
func (st *sideState) openGlance(t sideTab) bool {
	if st.glance.want != t.id {
		return false
	}
	old := st.glance.id
	st.glance = glanceTab{id: t.id}
	fp := st.preview(old)
	if st.find(old) == nil || fp != nil && (fp.edit != nil || fp.opening) {
		return false
	}
	fp.end()
	delete(st.previews, old)
	*st.find(old) = t
	return true
}

// openGlance opens a file clicked in the tree, in the shared tab when the
// setting says so.
func (s *Shell) openGlance(v *wsView, path string) {
	if !s.ownSettings().Diff.PreviewTabs {
		s.openPicked(v, path, 0)
		return
	}
	if d := &v.desk; s.files.desk != nil && d.layout != nil {
		key, ok := deskFileKey(v, s.files.desk, path)
		there := d.windows[key] != nil
		if g, _ := d.layout.Find(key); g != nil {
			there = true
		}
		if ok && d.openTreeFile(v, s.files.desk, path, 0) {
			s.noteRecent(v.ws.ID, path)
			if there {
				return
			}
			group, open := s.files.desk.group, d.pending
			d.edit(func() {
				open()
				old := d.glance
				d.glance = key
				g, i := d.layout.Find(old)
				if g == nil || g.ID != group || old == key || g.Tabs[i].Name != "" || g.Tabs[i].Color != 0 {
					return
				}
				d.layout.Close(old, false)
				d.release(old)
			})
			return
		}
	}
	if st := s.sideOf(v); st.find(fileTabID(path)) == nil {
		st.glance.want = fileTabID(path)
	}
	s.openAt(v, path, 0)
}

func deskFileKey(v *wsView, at *deskTree, path string) (string, bool) {
	rel, err := filepath.Rel(deskDir(v, at.owner), path)
	return tabs.Tab{Kind: tabs.File, TaskID: at.owner, Resource: rel}.Key(), err == nil
}

// keepGlance has path stay open in its tab.
func (s *Shell) keepGlance(v *wsView, path string) {
	if st := s.sideOf(v); st != nil {
		st.glance.drop(fileTabID(path))
	}
	if d := &v.desk; s.files.desk != nil {
		if key, ok := deskFileKey(v, s.files.desk, path); ok && d.glance == key {
			d.glance = ""
		}
	}
}

// blameByDefault reports whether a file of kind opens with each line's author:
// code does when the setting is on. The other kinds have a page of their own
// that the authors would take the place of.
func (s *Shell) blameByDefault(kind filepreview.Kind) bool {
	return kind == filepreview.KindCode && !s.isRemote() && s.ownSettings().Diff.InlineBlame
}

// previewPage is the address of a file's built-in preview as the settings
// have it open.
func (s *Shell) previewPage(srv *filepreview.Server, path string, dark, blame bool) string {
	u := srv.URLWithBlame(path, dark, blame)
	if s.ownSettings().Diff.MarkdownSource {
		u = filepreview.MarkdownSource(u)
	}
	return u
}
