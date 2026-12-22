package tablayout

import "slices"

// Clone isolates background saves and restored windows from later UI edits.
func (l *Layout) Clone() *Layout {
	if l == nil {
		return nil
	}
	out := *l
	out.Root = l.Root.clone()
	out.Recent = slices.Clone(l.Recent)
	out.Closed = slices.Clone(l.Closed)
	return &out
}

func (n *Node) clone() *Node {
	if n == nil {
		return nil
	}
	out := *n
	out.Tabs = slices.Clone(n.Tabs)
	out.First, out.Second = n.First.clone(), n.Second.clone()
	return &out
}
