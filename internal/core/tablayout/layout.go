// Package tablayout owns the split tree and selection history of one workspace.
// A tab references a resource. Moving or closing it never stops the resource.
package tablayout

import (
	"slices"
	"strconv"
)

type Kind string

const (
	Task     Kind = "task" // empty owner denotes the new task composer
	Terminal Kind = "terminal"
	Browser  Kind = "browser"
	File     Kind = "file"
	Tree     Kind = "tree"
	Changes  Kind = "changes"
)

type Tab struct {
	Kind     Kind
	TaskID   string
	Resource string // browser page ID or path relative to the task directory
	Name     string
	Color    int
	Pinned   bool `json:",omitempty"`
}

func (t Tab) Key() string { return string(t.Kind) + "\x00" + t.TaskID + "\x00" + t.Resource }

type Node struct {
	ID            int
	Vertical      bool
	Ratio         float32
	First, Second *Node
	Tabs          []Tab
	Active        string
	Owner         string `json:",omitempty"` // task context for empty panes and browser tabs
}

func (n *Node) ContextTask() string {
	if t := n.Selected(); t != nil && t.Kind != Browser {
		return t.TaskID
	}
	return n.Owner
}

func (n *Node) Selected() *Tab {
	for i := range n.Tabs {
		if n.Tabs[i].Key() == n.Active {
			return &n.Tabs[i]
		}
	}
	return nil
}

func (n *Node) Leaves(visit func(*Node)) {
	if n.First == nil {
		visit(n)
		return
	}
	n.First.Leaves(visit)
	n.Second.Leaves(visit)
}

type ClosedTab struct {
	Tab          Tab
	Group, Index int
}

type Layout struct {
	Root   *Node
	Focus  int
	Zoom   bool
	Recent []string
	Closed []ClosedTab
	Next   int
}

func New(t Tab) *Layout {
	l := &Layout{Root: &Node{ID: 1}, Focus: 1, Next: 2}
	l.Open(l.Root, t)
	return l
}

func (l *Layout) Group(id int) (found *Node) {
	l.Root.Leaves(func(n *Node) {
		if n.ID == id {
			found = n
		}
	})
	return
}

func (l *Layout) Find(key string) (group *Node, index int) {
	l.Root.Leaves(func(n *Node) {
		for i, t := range n.Tabs {
			if t.Key() == key {
				group, index = n, i
				break
			}
		}
	})
	return
}

func (l *Layout) Select(n *Node, key string) {
	if n == nil {
		return
	}
	if key == "" && len(n.Tabs) == 0 {
		l.Focus = n.ID
		return
	}
	if !slices.ContainsFunc(n.Tabs, func(t Tab) bool { return t.Key() == key }) {
		return
	}
	n.Active, l.Focus = key, n.ID
	if t := n.Selected(); t.Kind != Browser {
		n.Owner = t.TaskID
	}
	l.Recent = slices.DeleteFunc(l.Recent, func(k string) bool { return key == k })
	l.Recent = slices.Insert(l.Recent, 0, key)
}

func (l *Layout) Open(n *Node, t Tab) {
	key := t.Key()
	if g, _ := l.Find(key); g != nil {
		l.Select(g, key)
		return
	}
	l.Closed = slices.DeleteFunc(l.Closed, func(c ClosedTab) bool { return c.Tab.Key() == key })
	n.Tabs = append(n.Tabs, t)
	l.Select(n, key)
}

type Edge string

const (
	Center Edge = ""
	Left   Edge = "left"
	Right  Edge = "right"
	Up     Edge = "up"
	Down   Edge = "down"
)

func DropEdge(x, y, w, h float32, source bool) Edge {
	if w <= 0 || h <= 0 || source && y < 18 {
		return Center
	}
	switch {
	case x < w/5:
		return Left
	case x > w*4/5:
		return Right
	case y < h/5:
		return Up
	case y > h*4/5:
		return Down
	}
	return Center
}

func (l *Layout) replace(n, with *Node) {
	var walk func(**Node)
	walk = func(p **Node) {
		if *p == n {
			*p = with
			return
		}
		if (*p).First != nil {
			walk(&(*p).First)
			walk(&(*p).Second)
		}
	}
	walk(&l.Root)
}

func (l *Layout) Split(n *Node, e Edge) *Node {
	fresh := &Node{ID: l.Next, Owner: n.ContextTask()}
	l.Next++
	branch := &Node{First: n, Second: fresh, Vertical: e == Up || e == Down, Ratio: .5}
	if e == Left || e == Up {
		branch.First, branch.Second = fresh, n
	}
	l.replace(n, branch)
	l.Focus, l.Zoom = fresh.ID, false
	return fresh
}

func (n *Node) Resize(r float32) { n.Ratio = max(.15, min(.85, r)) }

// Equalize shares space between consecutive splits on the same axis.
func (n *Node) Equalize() {
	if n.First == nil {
		return
	}
	var count func(*Node) float32
	count = func(c *Node) float32 {
		if c.First == nil || c.Vertical != n.Vertical {
			return 1
		}
		return count(c.First) + count(c.Second)
	}
	n.Resize(count(n.First) / count(n))
	n.First.Equalize()
	n.Second.Equalize()
}

func (l *Layout) Collapse(empty *Node) {
	if len(empty.Tabs) > 0 || empty == l.Root {
		return
	}
	var walk func(*Node)
	walk = func(n *Node) {
		switch {
		case n.First == nil:
			return
		case n.First == empty:
			l.replace(n, n.Second)
		case n.Second == empty:
			l.replace(n, n.First)
		default:
			walk(n.First)
			walk(n.Second)
		}
	}
	walk(l.Root)
	if l.Focus == empty.ID {
		var next *Node
		for _, k := range l.Recent {
			if g, _ := l.Find(k); g != nil && g.Active == k {
				next = g
				break
			}
		}
		if next == nil {
			l.Root.Leaves(func(n *Node) { next = n })
		}
		l.Select(next, next.Active)
	}
	if l.Root.First == nil {
		l.Zoom = false
	}
}

func (l *Layout) remove(n *Node, i int) Tab {
	t := n.Tabs[i]
	key := t.Key()
	n.Tabs = slices.Delete(n.Tabs, i, i+1)
	l.Recent = slices.DeleteFunc(l.Recent, func(k string) bool { return k == key })
	if n.Active == key {
		n.Active = ""
		if len(n.Tabs) > 0 {
			n.Active = n.Tabs[min(i, len(n.Tabs)-1)].Key()
			for _, k := range l.Recent {
				if g, _ := l.Find(k); g == n {
					n.Active = k
					break
				}
			}
		}
		if l.Focus == n.ID {
			l.Select(n, n.Active)
		}
	}
	return t
}

// Move takes an insertion boundary in the original order, before removal.
func (l *Layout) Move(key string, to *Node, at int, e Edge) {
	from, i := l.Find(key)
	if from == nil || to == nil || from == to && e != Center && len(from.Tabs) == 1 {
		return
	}
	if e != Center {
		to = l.Split(to, e)
	}
	if from == to && i < at {
		at--
	}
	t := l.remove(from, i)
	to.Tabs = slices.Insert(to.Tabs, max(0, min(at, len(to.Tabs))), t)
	l.Select(to, key)
	if from != to {
		l.Collapse(from)
	}
}

func (l *Layout) Close(key string, remember bool) {
	n, i := l.Find(key)
	if n == nil {
		return
	}
	t := l.remove(n, i)
	if remember {
		l.Closed = append(l.Closed, ClosedTab{t, n.ID, i})
		if len(l.Closed) > 30 {
			l.Closed = l.Closed[1:]
		}
	}
	l.Collapse(n)
}

func (l *Layout) Reopen() {
	if len(l.Closed) == 0 {
		return
	}
	last := l.Closed[len(l.Closed)-1]
	l.Closed = l.Closed[:len(l.Closed)-1]
	n := l.Group(last.Group)
	if n == nil {
		n = l.Group(l.Focus)
	}
	if g, _ := l.Find(last.Tab.Key()); g == nil {
		n.Tabs = slices.Insert(n.Tabs, max(0, min(last.Index, len(n.Tabs))), last.Tab)
	}
	l.Open(n, last.Tab)
}

func (l *Layout) NewPage() Tab {
	l.Next++
	return Tab{Kind: Browser, Resource: "web:main-" + strconv.Itoa(l.Next)}
}

// Merge keeps visual order and the chosen tab even when some leaves are empty.
func (l *Layout) Merge(target *Node) {
	var ordered []Tab
	l.Root.Leaves(func(g *Node) { ordered = append(ordered, g.Tabs...) })
	target.Tabs = ordered
	l.Root = target
	l.Zoom = false
	if target.Active == "" && len(l.Recent) > 0 {
		target.Active = l.Recent[0]
	}
	l.Select(target, target.Active)
}
