package shell

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type diffPrefs struct {
	Split  bool
	Spaces bool
	Wrap   bool
	Fold   bool
	Tree   bool
}

func (s *Shell) diffPrefsPath() string { return filepath.Join(s.App.Layout.Root, "diff-view.json") }

// Keep the viewer's local display options separate from shared settings.
func writeDiffPrefs(name string, p diffPrefs) error {
	obj := map[string]json.RawMessage{}
	data, err := os.ReadFile(name)
	if err == nil {
		if err = json.Unmarshal(data, &obj); err != nil {
			return err
		}
		if err = fsutil.WriteFile(name+".bak", data, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	for k, v := range map[string]bool{"Tree": p.Tree, "Split": p.Split, "Spaces": p.Spaces, "Wrap": p.Wrap, "Fold": p.Fold} {
		obj[k], _ = json.Marshal(v)
	}
	return fsutil.WriteJSON(name, obj, 0600)
}
