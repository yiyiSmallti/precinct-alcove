package mailbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
)

func ask(t *testing.T, n *node, id, peer string) {
	t.Helper()
	_, err := n.Ask(Op{ID: id, Peer: peer, Method: "x", Params: json.RawMessage(`{}`)})
	must(t, err)
}

// A receiver that lost work it had confirmed, or its outcome, is asked after
// it: the sender hears of every op, and none runs a second time.
func TestLostWorkIsSettled(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(*testing.T, *node)
	}{
		{"deleted", func(t *testing.T, b *node) { must(t, os.Remove(b.path)) }},
		{"damaged", func(t *testing.T, b *node) {
			raw, err := os.ReadFile(b.path)
			must(t, err)
			raw[12] ^= 1
			must(t, os.WriteFile(b.path, raw, 0o600))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := newNode(t, "A"), newNode(t, "B")
			ask(t, a, "queued", "B")
			ask(t, a, "begun", "B")
			mail := post(t, a, Message{From: ada, To: on(bob, "B"), Body: "x"})
			exchange(t, a, b)
			must(t, b.Begin("A", "begun"))
			b.Close()
			tc.lose(t, b)
			b.open()
			exchange(t, a, b)
			b.work()
			exchange(t, a, b)
			for _, id := range []string{"queued", "begun"} {
				if o, _ := a.Op(id); o.State != OpDone || o.Code != CodeInterrupted {
					t.Fatalf("%+v", o)
				}
			}
			if len(b.ran) != 0 {
				t.Fatalf("ran %v", b.ran)
			}
			if p := a.Peers()["B"]; p.Queued+p.Awaiting != 0 {
				t.Fatalf("still counted: %+v", p)
			}
			get(t, b, mail.ID)
			ask(t, a, "next", "B")
			exchange(t, a, b)
			b.work()
			exchange(t, a, b)
			if o, _ := a.Op("next"); o.State != OpDone || o.Failed() {
				t.Fatalf("%+v", o)
			}
		})
	}
}

// An older copy of the receiver's journal is whole, but behind: it notices.
func TestJournalFromABackup(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	post(t, a, Message{From: ada, To: on(bob, "B"), Body: "x"})
	exchange(t, a, b)
	backup, err := os.ReadFile(b.path)
	must(t, err)
	ask(t, a, "o", "B")
	q := post(t, a, Message{From: ada, To: on(bob, "B"), Type: Question, Body: "?"})
	exchange(t, a, b)
	b.Close()
	must(t, os.WriteFile(b.path, backup, 0o600))
	b.open()
	exchange(t, a, b)
	exchange(t, a, b)
	if o, _ := a.Op("o"); o.Code != CodeInterrupted {
		t.Fatalf("%+v", o)
	}
	get(t, b, q.ID)
}

// The asker loses an outcome and an answer it had confirmed: both come again.
func TestLostOutcomeComesAgain(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	ask(t, a, "o", "B")
	q := post(t, a, Message{From: ada, To: on(bob, "B"), Type: Question, Body: "?"})
	exchange(t, a, b)
	a.Close()
	backup, err := os.ReadFile(a.path)
	must(t, err)
	a.open()
	b.work()
	ans := post(t, b, Message{From: bob, ReplyTo: q.ID, Body: "好"})
	exchange(t, a, b)
	a.Close()
	must(t, os.WriteFile(a.path, backup, 0o600))
	a.open()
	exchange(t, a, b)
	exchange(t, a, b)
	if o, _ := a.Op("o"); o.State != OpDone || o.Failed() || b.ran["o"] != 1 {
		t.Fatalf("%+v, ran %d times", o, b.ran["o"])
	}
	if m := get(t, a, q.ID); m.Answer != "好" {
		t.Fatalf("%+v", m)
	}
	get(t, a, ans.ID)
}

// Work for a device without a mailbox leaves nothing behind, however much
// there is, and what else waits for it keeps its order for an update.
func TestNoMailboxLeavesNoQueue(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	post(t, a, Message{ID: "m1", From: ada, To: on(bob, "B"), Body: "x"})
	for i := range 30 {
		id := fmt.Sprint("o", i)
		ask(t, a, id, "B")
		if _, err := a.Outgoing("B"); err != nil { // refused
			t.Fatal(err)
		}
		must(t, a.Refused("B"))
		if ok, err := a.Direct(id); err != nil || !ok {
			t.Fatal(ok, err)
		}
		must(t, a.Redirect(id))
		if ok, _ := a.Direct(id); !ok {
			t.Fatal("not taken again")
		}
		must(t, a.FinishDirect(id, nil, 0, ""))
	}
	post(t, a, Message{ID: "m2", From: ada, To: on(bob, "B"), Body: "x"})
	if p := a.Peers()["B"]; p.Queued != 2 || p.Ops != 0 || p.Awaiting != 0 {
		t.Fatalf("%+v", p)
	}
	a.restart()
	exchange(t, a, b)
	if ms := b.Messages(nil); len(ms) != 2 || ms[0].ID != "m1" || ms[1].ID != "m2" {
		t.Fatalf("%+v", ms)
	}
	if len(b.Ops(nil)) != 0 {
		t.Fatal("work done directly came over the link too")
	}
}

// A refused frame did not arrive: work in it can still be taken back, and
// work withdrawn while it was under way is not done directly either.
func TestWithdrawFromADeviceWithoutMailbox(t *testing.T) {
	a := newNode(t, "A")
	ask(t, a, "one", "B")
	ask(t, a, "two", "B")
	if _, err := a.Outgoing("B"); err != nil {
		t.Fatal(err)
	}
	if gone, _ := a.TakeBack("one"); gone {
		t.Fatal("took back what may have arrived")
	}
	if gone, err := a.WithdrawOp("one"); err != nil || gone {
		t.Fatal(gone, err)
	}
	must(t, a.Refused("B"))
	if ok, err := a.Direct("one"); err != nil || ok {
		t.Fatal("done though withdrawn", err)
	}
	if o, _ := a.Op("one"); o.Code != CodeWithdrawn {
		t.Fatalf("%+v", o)
	}
	if gone, err := a.TakeBack("two"); err != nil || !gone {
		t.Fatal(gone, err)
	}
	must(t, a.Refused("B"))
	if p := a.Peers()["B"]; p.Queued != 0 || p.Awaiting != 0 {
		t.Fatalf("%+v", p)
	}
}

// A device that took work through its mailbox and lost the mailbox since
// is not asked to do it a second time.
func TestDirectLeavesWhatWasTaken(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	ask(t, a, "o", "B")
	exchange(t, a, b)
	must(t, a.Refused("B"))
	if ok, err := a.Direct("o"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := a.Redirect("o"); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
}
