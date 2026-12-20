package app

import (
	"path/filepath"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

var managedHooks sync.Map // data root → *termsess.ManagedHooks

// StatusHooks keeps Alcove's status hooks in the configuration of the
// programs that take them, beside the hook script (TerminalHook).
func (a *App) StatusHooks() *termsess.ManagedHooks {
	root := filepath.Join(a.Layout.Root, "terminal")
	m, _ := managedHooks.LoadOrStore(root, termsess.NewManagedHooks(root))
	return m.(*termsess.ManagedHooks)
}
