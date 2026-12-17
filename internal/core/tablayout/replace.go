package tablayout

import "strings"

// ReplaceTask points everything that shows task from, or a file of it, at
// the task that took its place.
func (l *Layout) ReplaceTask(from, to string) {
	key := func(k string) string {
		if p := strings.SplitN(k, "\x00", 3); len(p) == 3 && p[1] == from {
			return p[0] + "\x00" + to + "\x00" + p[2]
		}
		return k
	}
	l.Root.Leaves(func(n *Node) {
		for i := range n.Tabs {
			if n.Tabs[i].TaskID == from {
				n.Tabs[i].TaskID = to
			}
		}
		n.Active = key(n.Active)
		if n.Owner == from {
			n.Owner = to
		}
	})
	for i, k := range l.Recent {
		l.Recent[i] = key(k)
	}
	for i := range l.Closed {
		if l.Closed[i].Tab.TaskID == from {
			l.Closed[i].Tab.TaskID = to
		}
	}
}
