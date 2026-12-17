package tablayout

import (
	"bytes"
	"os"
	"reflect"
	"testing"
)

func TestLayoutCrossGroupAndHistory(t *testing.T) {
	a := Tab{Kind: Task, TaskID: "a", Name: "调试", Color: 3}
	b := Tab{Kind: Changes, TaskID: "a"}
	c := Tab{Kind: File, Resource: "main.go"}
	l := New(a)
	left := l.Root
	l.Open(left, b)
	l.Open(left, c)
	l.Move(a.Key(), left, 3, Center)
	if left.Tabs[2] != a {
		t.Fatal(left.Tabs)
	}
	l.Move(b.Key(), left, 0, Right)
	right := l.Root.Second
	l.Move(c.Key(), right, 0, Up)
	if !l.Root.Second.Vertical || l.Root.Second.First.Active != c.Key() || !l.valid() {
		t.Fatal("nested move")
	}
	l.Move(c.Key(), left, 0, Center)
	if l.Root.Second != right || len(left.Tabs) != 2 || left.Tabs[0] != c {
		t.Fatal("empty child not collapsed")
	}
	l.Close(a.Key(), true)
	l.Close(b.Key(), true)
	if l.Root != left || left.Active != c.Key() {
		t.Fatal("wrong survivor")
	}
	l.Reopen()
	l.Reopen()
	if l.Root.Selected() == nil || *l.Root.Selected() != a || !l.valid() {
		t.Fatal("lost tab metadata or selection")
	}
}

func TestLayoutDropAndSizing(t *testing.T) {
	for _, tc := range []struct {
		x, y   float32
		source bool
		want   Edge
	}{
		{4, 50, false, Left}, {99, 20, false, Right}, {50, 10, false, Up}, {50, 90, false, Down}, {50, 10, true, Center}, {50, 50, false, Center},
	} {
		if got := DropEdge(tc.x, tc.y, 100, 100, tc.source); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	l := New(Tab{Kind: Task})
	l.Split(l.Split(l.Root, Right), Right)
	l.Root.Resize(-2)
	if l.Root.Ratio != .15 {
		t.Fatal(l.Root.Ratio)
	}
	l.Root.Equalize()
	if l.Root.Ratio != float32(1.0/3) || l.Root.Second.Ratio != .5 {
		t.Fatal("three panes should be equally wide")
	}
}

func TestLayoutStore(t *testing.T) {
	path := Path(t.TempDir(), "../../outside")
	l := New(Tab{Kind: Task, TaskID: "a"})
	r := l.Split(l.Root, Down)
	l.Open(r, l.NewPage())
	l.Zoom = true
	if err := Save(path, l); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, l) {
		t.Fatalf("round trip: %v %v", got, err)
	}
	old, _ := os.ReadFile(path)
	if err := Save(path, nil); err != nil {
		t.Fatal(err)
	}
	backup, _ := os.ReadFile(path + ".bak")
	if !bytes.Equal(backup, old) {
		t.Fatal("backup does not match")
	}
	if got, err := Load(path); got != nil || err != nil {
		t.Fatal("reset", got, err)
	}
	for _, bad := range [][]byte{[]byte("{"), bytes.Replace(old, []byte("{"), []byte(`{"future":1,`), 1), bytes.Replace(old, []byte(`"Ratio": 0.5`), []byte(`"Ratio": -1`), 1)} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if err := Save(path, l); err == nil {
			t.Fatal("overwrote unknown state")
		}
		if data, _ := os.ReadFile(path); !bytes.Equal(data, bad) {
			t.Fatal("data loss")
		}
	}
}

func TestLayoutMergeAndCloseBound(t *testing.T) {
	a := Tab{Kind: Task, TaskID: "a"}
	l := New(a)
	right := l.Split(l.Root, Right)
	for i := 0; i < 40; i++ {
		page := l.NewPage()
		l.Open(right, page)
		l.Close(page.Key(), true)
		right = l.Split(l.Root, Right)
	}
	if len(l.Closed) != 30 {
		t.Fatal("unbounded history")
	}
	l.Merge(right)
	if len(right.Tabs) != 1 || right.Active != a.Key() || !l.valid() {
		t.Fatalf("merge %+v", right)
	}
	l.Reopen()
	if len(right.Tabs) != 2 || !l.valid() {
		t.Fatal("closed group fallback")
	}
}
