//go:build e2e

package e2e

import (
	"path/filepath"
	"slices"
	"strings"
)

// envDirs is the folder list variable name holds in env without Alcove's own
// skills, which every launch of a workspace gets after the plugins'
// (internal/app/builtinskills.go).
func envDirs(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			dirs := slices.DeleteFunc(filepath.SplitList(v), func(dir string) bool {
				return filepath.Base(filepath.Dir(dir)) == "builtin-skills"
			})
			return strings.Join(dirs, string(filepath.ListSeparator))
		}
	}
	return ""
}
