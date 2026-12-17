package mailbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// node is one device: its store, and what its ops did.
type node struct {
	t    *testing.T
	name string
	path string
	*Store
	ran map[string]int
}

func newNode(t *testing.T, name string) *node {
	n := &node{t: t, name: name, path: filepath.Join(t.TempDir(), "mail.log"), ran: map[string]int{}}
	n.open()
	t.Cleanup(func() { n.Close() })
	return n
}

func (n *node) open() {
	n.t.Helper()
	s, err := Open(n.path, Options{})
	if err != nil {
		n.t.Fatal(err)
	}
	n.Store = s
}

func (n *node) restart() {
	n.t.Helper()
	if err := n.Close(); err != nil {
		n.t.Fatal(err)
	}
	n.open()
}

// work runs what is queued, counting each run.
func (n *node) work() {
	n.t.Helper()
	for _, o := range n.Ops(func(o Op) bool { return o.In && o.State == OpQueued }) {
		must(n.t, n.Begin(o.Peer, o.ID))
		n.ran[o.ID]++
		must(n.t, n.Finish(o.Peer, o.ID, json.RawMessage(`"`+o.ID+`"`), 0, ""))
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func post(t *testing.T, n *node, m Message) Message {
	t.Helper()
	m, err := n.Post(m)
	must(t, err)
	return m
}

func get(t *testing.T, n *node, id string) Message {
	t.Helper()
	m, ok := n.Get(id)
	if !ok {
		t.Fatalf("%s has no %s", n.name, id)
	}
	return m
}

// exchange is one good round both ways.
func exchange(t *testing.T, a, b *node) {
	t.Helper()
	for range 3 {
		f, err := a.Outgoing(b.name)
		must(t, err)
		_, err = b.Receive(a.name, wire(t, f))
		must(t, err)
		f, err = b.Outgoing(a.name)
		must(t, err)
		_, err = a.Receive(b.name, wire(t, f))
		must(t, err)
	}
}

func wire(t *testing.T, f Frame) Frame {
	raw, err := json.Marshal(f)
	must(t, err)
	var out Frame
	must(t, json.Unmarshal(raw, &out))
	return out
}

const ada, bob = "session:w/ada", "session:w/bob"

func on(addr, device string) string {
	a, _ := ParseAddr(addr)
	return a.On(device).String()
}

// Two devices over a link that loses, repeats and reorders frames, with
// either one restarting at any moment: everything arrives once, in order.
func TestUnreliableLink(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 7))
			a, b := newNode(t, "A"), newNode(t, "B")
			type packet struct {
				to, from *node
				f        Frame
			}
			var air []packet
			const total = 70
			sent := 0
			done := func() bool {
				if sent < total {
					return false
				}
				for _, n := range []*node{a, b} {
					for _, p := range n.Peers() {
						if p.Queued+p.Awaiting > 0 {
							return false
						}
					}
				}
				return true
			}
			var want []string
			for step := 0; !done(); step++ {
				if step > 20000 {
					t.Fatalf("never settled: %+v %+v", a.Peers(), b.Peers())
				}
				if sent < total && r.IntN(4) == 0 {
					id := fmt.Sprintf("m%d", sent)
					post(t, a, Message{ID: id, From: ada, To: on(bob, "B"), Body: id})
					_, err := a.Ask(Op{ID: "op" + id, Peer: "B", Method: "x", Params: json.RawMessage(`{}`)})
					must(t, err)
					want = append(want, id)
					sent++
				}
				from, to := a, b
				if r.IntN(2) == 0 {
					from, to = b, a
				}
				f, err := from.Outgoing(to.name)
				must(t, err)
				for range r.IntN(3) { // lost, once, twice
					air = append(air, packet{to, from, wire(t, f)})
				}
				r.Shuffle(len(air), func(i, j int) { air[i], air[j] = air[j], air[i] })
				for len(air) > 0 && r.IntN(3) > 0 {
					p := air[0]
					air = air[1:]
					_, err := p.to.Receive(p.from.name, p.f)
					must(t, err)
				}
				if r.IntN(3) == 0 {
					b.work()
				}
				if r.IntN(40) == 0 {
					a.restart()
				}
				if r.IntN(40) == 0 {
					b.restart()
				}
			}
			var got []string
			for _, m := range b.Messages(nil) {
				got = append(got, m.ID)
				if m.From != on(ada, "A") || m.To != bob {
					t.Fatalf("addresses %s → %s", m.From, m.To)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got %v", got)
			}
			for _, id := range want {
				if b.ran["op"+id] != 1 {
					t.Fatalf("op%s ran %d times", id, b.ran["op"+id])
				}
				if o, _ := a.Op("op" + id); o.State != OpDone || string(o.Result) != `"op`+id+`"` {
					t.Fatalf("outcome %+v", o)
				}
				if get(t, a, id).Sent.IsZero() {
					t.Fatalf("%s not noted as sent", id)
				}
			}
		})
	}
}

// A device that lost its journal neither blocks the link nor runs again
// what the other still knows the outcome of.
func TestLostJournal(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	for i := range 5 {
		post(t, a, Message{ID: fmt.Sprint("a", i), From: ada, To: on(bob, "B"), Body: "x"})
		post(t, b, Message{ID: fmt.Sprint("b", i), From: bob, To: on(ada, "A"), Body: "x"})
	}
	exchange(t, a, b)
	post(t, a, Message{ID: "late", From: ada, To: on(bob, "B"), Body: "x"})
	a.Close()
	must(t, os.Remove(a.path))
	a.open()
	post(t, a, Message{ID: "new", From: ada, To: on(bob, "B"), Body: "x"})
	post(t, b, Message{ID: "back", From: bob, To: on(ada, "A"), Body: "x"})
	exchange(t, a, b)
	get(t, b, "new")
	get(t, a, "back")
	// "back" and "new", and what B sent before: nobody at A had read it.
	if got := len(a.Messages(nil)); got != 7 {
		t.Fatalf("A has %d messages", got)
	}
	// And the receiving side losing it: the rest still comes.
	b.Close()
	must(t, os.Remove(b.path))
	b.open()
	post(t, a, Message{ID: "again", From: ada, To: on(bob, "B"), Body: "x"})
	exchange(t, a, b)
	get(t, b, "again")
}

func TestDamagedJournal(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	for i := range 4 {
		post(t, a, Message{ID: fmt.Sprint("m", i), From: ada, To: on(bob, "B"), Body: "x"})
	}
	a.Close()
	raw, err := os.ReadFile(a.path)
	must(t, err)
	// A torn tail is dropped quietly.
	must(t, os.WriteFile(a.path, append(slices.Clone(raw), "1234"...), 0o600))
	a.open()
	if a.Salvaged() != "" || len(a.Messages(nil)) != 4 {
		t.Fatalf("salvaged %q, %d messages", a.Salvaged(), len(a.Messages(nil)))
	}
	a.Close()
	raw[len(raw)-20] ^= 1
	must(t, os.WriteFile(a.path, raw, 0o600))
	a.open()
	if a.Salvaged() == "" || len(a.Messages(nil)) != 3 {
		t.Fatalf("salvaged %q, %d messages", a.Salvaged(), len(a.Messages(nil)))
	}
	if kept, err := os.ReadFile(a.Salvaged()); err != nil || !slices.Equal(kept, raw) {
		t.Fatal("the damaged journal was not kept", err)
	}
	exchange(t, a, b)
	if len(b.Messages(nil)) != 3 {
		t.Fatal("the rest did not arrive")
	}
}

func TestReceipts(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	m := post(t, a, Message{From: ada, To: on(bob, "B"), Type: Question, Priority: High, Body: "红还是蓝？", Options: []string{"红", "蓝"}})
	exchange(t, a, b)
	got := b.Waiting()
	if len(got) != 1 || got[0].Priority != High || len(got[0].Options) != 2 {
		t.Fatalf("waiting %+v", got)
	}
	must(t, b.MarkDelivered(m.ID))
	exchange(t, a, b)
	if x := get(t, a, m.ID); x.Delivered.IsZero() || !x.Read.IsZero() || !x.Open() {
		t.Fatalf("after delivery %+v", x)
	}
	if _, err := b.Post(Message{From: "session:w/eve", ReplyTo: m.ID, Body: "绿"}); !errors.Is(err, ErrNotYours) {
		t.Fatalf("a stranger answered: %v", err)
	}
	ans := post(t, b, Message{From: bob, ReplyTo: m.ID, Body: "蓝"})
	if again := post(t, b, Message{From: bob, ReplyTo: m.ID, Body: "蓝"}); again.ID != ans.ID {
		t.Fatal("the same answer made a second reply")
	}
	if _, err := b.Post(Message{From: bob, ReplyTo: m.ID, Body: "红"}); !errors.Is(err, ErrAnswered) {
		t.Fatalf("a second answer: %v", err)
	}
	exchange(t, a, b)
	if x := get(t, a, m.ID); x.Open() || x.Answer != "蓝" || x.Read.IsZero() {
		t.Fatalf("after the answer %+v", x)
	}
	if r := get(t, a, ans.ID); r.Thread != m.ID || r.To != ada || r.From != on(bob, "B") {
		t.Fatalf("reply %+v", r)
	}
	// Nobody there: the sender learns why.
	lost := post(t, a, Message{From: ada, To: on("session:w/none", "B"), Body: "x"})
	exchange(t, a, b)
	must(t, b.Fail(lost.ID, "没有这个对话"))
	exchange(t, a, b)
	if get(t, a, lost.ID).Error != "没有这个对话" {
		t.Fatal("the failure did not come back")
	}
	// Taken back: it can no longer be answered.
	q := post(t, a, Message{From: ada, To: on(bob, "B"), Type: Gate, Body: "继续？"})
	exchange(t, a, b)
	must(t, a.WithdrawQuestion(q.ID, ada))
	exchange(t, a, b)
	if _, err := b.Post(Message{From: bob, ReplyTo: q.ID, Body: "是"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("answered a closed question: %v", err)
	}
}

func TestCheckAndAcknowledge(t *testing.T) {
	a := newNode(t, "A")
	m := post(t, a, Message{From: ada, To: bob, Body: "一"})
	for range 2 {
		if got, err := a.Check(bob, nil); err != nil || len(got) != 1 {
			t.Fatal(got, err)
		}
	}
	if len(a.Waiting()) != 0 {
		t.Fatal("picked up mail is still to be delivered")
	}
	if _, err := a.Check(ada, []string{m.ID}); !errors.Is(err, ErrNotYours) {
		t.Fatal(err)
	}
	if got, err := a.Check(bob, []string{m.ID}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if get(t, a, m.ID).Read.IsZero() {
		t.Fatal("not read")
	}
	if _, err := a.Post(Message{ID: m.ID, From: ada, To: bob, Body: "二"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

// A device cannot speak for another, nor confirm what is not its own.
func TestPeerSpeaksForItself(t *testing.T) {
	b := newNode(t, "B")
	m := post(t, b, Message{From: bob, To: on(ada, "A"), Body: "x"})
	forged, _ := json.Marshal(Message{ID: "f", From: on(ada, "A"), To: bob, Body: "x"})
	stolen, _ := json.Marshal(receipt{Read: time.Now()})
	_, err := b.Receive("C", Frame{Epoch: 1, Items: []Item{{Seq: 1, Kind: itemMail, ID: "f", Body: forged}, {Seq: 2, Kind: itemReceipt, ID: m.ID, Body: stolen}, {Seq: 3, Kind: "later-kind"}, {Seq: 4, Kind: itemMail, ID: "g", Body: json.RawMessage(`7`)}}})
	must(t, err)
	if got := get(t, b, "f").From; got != on(ada, "C") {
		t.Fatalf("from %s", got)
	}
	if !get(t, b, m.ID).Read.IsZero() {
		t.Fatal("C confirmed A's mail")
	}
	if f, _ := b.Outgoing("C"); f.Ack != 4 {
		t.Fatalf("a bad item stuck the link: %v", f)
	}
}

func TestWithdrawOp(t *testing.T) {
	a, b := newNode(t, "A"), newNode(t, "B")
	ask := func(id string) {
		_, err := a.Ask(Op{ID: id, Peer: "B", Method: "x", Params: json.RawMessage(`{}`)})
		must(t, err)
	}
	ask("never")
	if gone, err := a.WithdrawOp("never"); err != nil || !gone {
		t.Fatal(gone, err)
	}
	ask("late")
	if _, err := a.Outgoing("B"); err != nil { // may have arrived
		t.Fatal(err)
	}
	if gone, err := a.WithdrawOp("late"); err != nil || gone {
		t.Fatal(gone, err)
	}
	exchange(t, a, b)
	b.work()
	if len(b.ran) != 0 {
		t.Fatalf("ran %v", b.ran)
	}
	if o, _ := a.Op("late"); o.Code != CodeWithdrawn {
		t.Fatalf("late %+v", o)
	}
	ask("ok")
	exchange(t, a, b)
	b.work()
	exchange(t, a, b)
	if o, _ := a.Op("ok"); o.State != OpDone || o.Failed() {
		t.Fatalf("ok %+v", o)
	}
	ask("gone")
	must(t, a.Forget("B", "已解除配对"))
	if o, _ := a.Op("gone"); o.Code != CodeUnpaired {
		t.Fatalf("gone %+v", o)
	}
}

func TestDirect(t *testing.T) {
	a := newNode(t, "A")
	_, err := a.Ask(Op{ID: "o", Peer: "B", Method: "x", Params: json.RawMessage(`{}`)})
	must(t, err)
	if ok, err := a.Direct("o"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, _ := a.Direct("o"); ok {
		t.Fatal("taken twice")
	}
	if f, _ := a.Outgoing("B"); len(f.Items) != 0 {
		t.Fatalf("still on the link: %v", f)
	}
	must(t, a.FinishDirect("o", nil, 0, ""))
}

func TestWaitsAndCompaction(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "mail.log")
	s, err := Open(path, Options{Now: func() time.Time { return now }})
	must(t, err)
	w, err := s.PutWait(Wait{Owner: ada, Tasks: []string{"card/1"}})
	must(t, err)
	open, err := s.PutWait(Wait{Owner: ada, Tasks: []string{"card/2"}})
	must(t, err)
	for range 2 {
		must(t, s.EndWait(w.ID, &Message{Type: Done, Body: "完成"}))
	}
	if got := s.Waiting(); len(got) != 1 || got[0].To != ada {
		t.Fatalf("told %+v", got)
	}
	must(t, s.MarkRead(s.Waiting()[0].ID))
	q, err := s.Post(Message{From: ada, To: User, Type: Question, Body: "?"})
	must(t, err)
	_, err = s.Post(Message{From: ada, To: on(bob, "B"), Body: "x"})
	must(t, err)
	now = now.Add(60 * 24 * time.Hour)
	must(t, s.update(func(t *tx) error { return s.compact() }))
	must(t, s.Close())
	s, err = Open(path, Options{Now: func() time.Time { return now }})
	must(t, err)
	defer s.Close()
	if ws := s.Waits(); len(ws) != 1 || ws[0].ID != open.ID {
		t.Fatalf("waits %+v", ws)
	}
	if ms := s.Messages(nil); len(ms) != 2 || ms[0].ID != q.ID {
		t.Fatalf("messages %+v", ms)
	}
	if s.Peers()["B"].Queued != 1 {
		t.Fatal("compaction dropped what was still to send")
	}
}
