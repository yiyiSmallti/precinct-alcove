package mailbox

import "testing"

func TestDirectLeavesWhatWasSent(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	ask(t, a, "o", "B")
	f, err := a.Outgoing("B")
	must(t, err)
	if len(f.Items) != 1 || f.Items[0].ID != "o" {
		t.Fatalf("frame %+v", f)
	}
	if a.Unsent("o") {
		t.Fatal("a sent op is still called unsent")
	}
	if ok, err := a.Direct("o"); err != nil || ok {
		t.Fatalf("Direct took a sent op: %v %v", ok, err)
	}
	if o, _ := a.Op("o"); o.State != OpQueued {
		t.Fatalf("op state %+v", o)
	}
	if _, err := b.Receive("A", wire(t, f)); err != nil {
		t.Fatal(err)
	}
	b.work()
	if b.ran["o"] != 1 {
		t.Fatalf("ran %d times", b.ran["o"])
	}
	exchange(t, a, b)
	if o, _ := a.Op("o"); o.State != OpDone || o.Failed() || b.ran["o"] != 1 {
		t.Fatalf("outcome %+v, ran %d times", o, b.ran["o"])
	}
}
