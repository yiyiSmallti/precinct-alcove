package browser

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// Grant is what one site may use: its origin, and the kinds of permission.
type Grant struct {
	Origin string
	Kinds  []string
}

// Granted reports whether origin may use all of kinds.
func (l *Library) Granted(origin string, kinds []string) bool {
	i := slices.IndexFunc(l.Grants, func(g Grant) bool { return g.Origin == origin })
	return i >= 0 && len(kinds) > 0 && !slices.ContainsFunc(kinds, func(k string) bool { return !slices.Contains(l.Grants[i].Kinds, k) })
}

// Grant lets origin use kinds from now on.
func (l *Library) Grant(origin string, kinds []string) {
	grants := slices.Clone(l.Grants)
	i := slices.IndexFunc(grants, func(g Grant) bool { return g.Origin == origin })
	if i < 0 {
		grants = append(grants, Grant{Origin: origin})
		i = len(grants) - 1
	}
	all := append(slices.Clone(grants[i].Kinds), kinds...)
	slices.Sort(all)
	grants[i].Kinds = slices.Compact(all)
	l.Grants = grants
}

// Revoke has origin ask again for kind.
func (l *Library) Revoke(origin, kind string) {
	var grants []Grant
	for _, g := range l.Grants {
		if g.Origin == origin {
			g.Kinds = slices.DeleteFunc(slices.Clone(g.Kinds), func(k string) bool { return k == kind })
		}
		if len(g.Kinds) > 0 {
			grants = append(grants, g)
		}
	}
	l.Grants = grants
}

// Saved reports whether the profile of scope keeps anything under root.
func Saved(root, scope string) bool {
	if root == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(root, "browser", ProfileID(scope)+".json"))
	return err == nil
}

// Remove deletes what the store kept. A save still on its way writes nothing.
func (s *Store) Remove() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = true
	var errs []error
	for _, p := range []string{s.path, s.path + ".bak"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
