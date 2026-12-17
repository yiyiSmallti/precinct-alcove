package shell

import (
	"context"
	"fmt"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
)

// Taking back a replacement made from the search: from its notice, the button
// beside 全部替换…, or ⌘Z in the tree.

// lastReplace is the last replacement in the folder dir that can be taken
// back, nil for none.
func (s *Shell) lastReplace(dir string) *treeChange {
	for _, fc := range slices.Backward(s.files.history) {
		if fc.replaced != nil && fc.dir == dir {
			return fc
		}
	}
	return nil
}

// takeBackReplace puts back what files had before a replacement, which left
// the history with busy set (takeBack). What was edited since is skipped.
func (s *Shell) takeBackReplace(fc *treeChange) {
	go func() {
		out := fc.replaced.Undo(context.Background(), func(path string) string {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.unsavedIn(path) {
				return tx("有没保存的修改")
			}
			return ""
		})
		texts := s.readEdited(out.Changed)
		left := fc.replaced.Files()
		s.post(func() {
			f := &s.files
			f.busy = false
			if left > 0 {
				f.history = append(f.history, fc)
			}
			s.staleFiles(fc.dir)
			s.filesRewritten(out.Changed, texts)
			note := fmt.Sprintf(tx("已撤销替换，恢复了 %d 个文件。"), len(out.Changed)) + skipNote(out.Skipped)
			if q := &f.search; q.on && q.dir == fc.dir {
				s.runSearch(0)
				q.note = note
			} else if len(out.Skipped) > 0 {
				s.notice = note
			}
		})
	}()
}

// skipNote says which files were left alone, and why.
func skipNote(skipped []fileops.ReplaceSkip) string {
	note := ""
	for i, sk := range skipped {
		if i == 5 {
			note += fmt.Sprintf(tx("等 %d 个文件"), len(skipped))
			break
		}
		if i == 0 {
			note += tx("跳过：")
		} else {
			note += tx("，")
		}
		note += fmt.Sprintf(tx("%s（%s）"), sk.RelPath, sk.Reason)
	}
	return note
}
