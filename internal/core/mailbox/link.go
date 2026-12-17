package mailbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	frameItems = 50
	frameBytes = 4 << 20
)

// Outgoing is the next frame for peer: the items it has not confirmed, as
// many as fit, and how far this device took its own. Taking a frame is
// recorded first, since it may arrive even if sending it fails.
func (s *Store) Outgoing(peer string) (Frame, error) {
	var f Frame
	err := s.update(func(t *tx) error {
		l := t.link(peer)
		f = Frame{Epoch: l.Epoch, Base: l.Acked, AckEpoch: l.InEpoch, Ack: l.Through}
		old := t.s.links[peer]
		if old == nil {
			t.putLink(l) // keep the epoch just said
			return nil
		}
		size := 0
		for _, it := range old.queue {
			if size += len(it.Body); len(f.Items) == frameItems || len(f.Items) > 0 && size > frameBytes {
				break
			}
			f.Items = append(f.Items, it)
		}
		if n := len(f.Items); n > 0 && f.Items[n-1].Seq > l.Tried {
			l.Tried = f.Items[n-1].Seq
			t.putLink(l)
		}
		return nil
	})
	return f, err
}

// Receive takes a frame from peer: what it confirms leaves the queue, and
// its items are stored in order, each once. It reports how many were new.
// A gap ends it; the peer sends the rest again.
func (s *Store) Receive(peer string, f Frame) (int, error) {
	moved := 0
	err := s.update(func(t *tx) error {
		moved = 0
		l := t.link(peer)
		if f.AckEpoch > l.Epoch {
			// The peer knows an epoch of ours that we lost.
			t.renumber(peer, f.AckEpoch)
			l = t.link(peer)
		}
		changed := false
		if ack := min(f.Ack, l.Next); f.AckEpoch == l.Epoch && ack > l.Acked {
			l.Acked, changed = ack, true
			for _, it := range t.s.links[peer].queue {
				if it.Seq > ack {
					break
				}
				if m, ok := t.msg(it.ID); ok && it.Kind == itemMail && m.Sent.IsZero() {
					m.Sent = t.now
					t.putMsg(m)
				}
			}
		}
		if f.Epoch > l.InEpoch {
			l.InEpoch, l.Through, changed = f.Epoch, f.Base, true
		}
		if f.Epoch == l.InEpoch {
			// Confirmed once but lost here since: it will not come again.
			if f.Base > l.Through {
				l.Through, changed = f.Base, true
			}
			for _, it := range f.Items {
				if it.Seq <= l.Through {
					continue
				}
				if it.Seq != l.Through+1 {
					break
				}
				l.Through, changed = it.Seq, true
				t.putLink(l) // the items below may send receipts
				if err := t.receive(peer, it); err != nil {
					return err
				}
				l = t.link(peer)
				moved++
			}
		}
		if changed {
			t.putLink(l)
		}
		return nil
	})
	return moved, err
}

func (t *tx) receive(peer string, it Item) error {
	switch it.Kind {
	case itemMail:
		return t.receiveMail(peer, it)
	case itemReceipt:
		t.receiveReceipt(peer, it)
	case itemOp:
		return t.receiveOp(peer, it)
	case itemCancel:
		if o, ok := t.op(true, peer, it.ID); ok && o.State == OpQueued {
			o.Error, o.Code = errWithdrawn, CodeWithdrawn
			return t.finishIn(o)
		}
	case itemResult:
		var r result
		o, ok := t.op(false, "", it.ID)
		if !ok || o.Peer != peer || o.State == OpDone {
			return nil
		}
		if json.Unmarshal(it.Body, &r) != nil {
			r = result{Error: "那台设备的答复读不懂", Code: CodeInterrupted}
		}
		o.Result, o.Error, o.Code = r.Result, r.Error, r.Code
		o.State, o.Ended = OpDone, t.now
		t.putOp(o)
	}
	return nil // a kind of a later version is skipped
}

const errWithdrawn = "已经撤回，没有执行"

func (t *tx) receiveOp(peer string, it Item) error {
	if o, ok := t.op(true, peer, it.ID); ok {
		if o.State == OpDone {
			return t.sendResult(o) // asked again: the same answer, not the work
		}
		return nil
	}
	var o Op
	if json.Unmarshal(it.Body, &o) != nil || it.ID == "" || o.Method == "" {
		return t.send(peer, itemResult, it.ID, result{Error: "请求无效", Code: -32602})
	}
	t.putOp(Op{ID: it.ID, Peer: peer, In: true, Method: o.Method, Lane: o.Lane, Params: o.Params, State: OpQueued, Created: t.now})
	return nil
}

func (t *tx) sendResult(o Op) error {
	return t.send(o.Peer, itemResult, o.ID, result{Result: o.Result, Error: o.Error, Code: o.Code})
}

func (t *tx) finishIn(o Op) error {
	o.State, o.Ended = OpDone, t.now
	t.putOp(o)
	return t.sendResult(o)
}

// Ask queues an op for a device. The same ID with the same request again is
// the same op, whatever became of it.
func (s *Store) Ask(o Op) (Op, error) {
	if o.ID == "" || o.Peer == "" || o.Method == "" || len(o.Params) > MaxParams || strings.ContainsRune(o.ID, 0) {
		return Op{}, ErrInvalid
	}
	err := s.update(func(t *tx) error {
		if old, ok := t.op(false, "", o.ID); ok {
			if old.Peer != o.Peer || old.Method != o.Method || !bytes.Equal(compactJSON(old.Params), compactJSON(o.Params)) {
				return ErrConflict
			}
			o = old
			return nil
		}
		if l := t.s.links[o.Peer]; l != nil && len(l.queue) >= maxQueue {
			return ErrFull
		}
		o.In, o.State, o.Created = false, OpQueued, t.now
		o.Result, o.Error, o.Code, o.Settled = nil, "", 0, false
		t.putOp(o)
		return t.send(o.Peer, itemOp, o.ID, Op{Method: o.Method, Lane: o.Lane, Params: o.Params})
	})
	return o, err
}

func compactJSON(raw []byte) []byte {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

// WithdrawOp takes an op back. withdrawn is true when it is certain that it
// never ran: it had not left this device. Otherwise the other device is
// asked to drop it if it has not begun, and the outcome still comes.
func (s *Store) WithdrawOp(id string) (withdrawn bool, err error) {
	err = s.update(func(t *tx) error {
		o, ok := t.op(false, "", id)
		if !ok {
			return ErrNotFound
		}
		if o.State != OpQueued {
			withdrawn = o.Code == CodeWithdrawn
			return nil
		}
		if l := t.s.links[o.Peer]; l != nil {
			for _, it := range l.queue {
				if it.Kind == itemOp && it.ID == id && it.Seq > l.Tried {
					t.void(o.Peer, it)
					o.State, o.Ended, o.Error, o.Code = OpDone, t.now, errWithdrawn, CodeWithdrawn
					t.putOp(o)
					withdrawn = true
					return nil
				}
			}
		}
		return t.send(o.Peer, itemCancel, id, nil)
	})
	return withdrawn, err
}

// void empties an item and keeps its number, so the others stay in order.
func (t *tx) void(peer string, it Item) {
	t.r.Out = append(t.r.Out, outItem{peer, Item{Seq: it.Seq, Kind: itemVoid}})
}

// Settle notes that the outcome of an op was acted on.
func (s *Store) Settle(id string) error {
	return s.change(opKey(false, "", id), func(_ *tx, o *Op) error { o.Settled = true; return nil })
}

// Annotate replaces the asker's own note on an op.
func (s *Store) Annotate(id string, note json.RawMessage) error {
	return s.change(opKey(false, "", id), func(_ *tx, o *Op) error { o.Note = note; return nil })
}

func (s *Store) change(key string, fn func(*tx, *Op) error) error {
	return s.update(func(t *tx) error {
		o, ok := t.s.ops[key]
		if !ok {
			return ErrNotFound
		}
		if err := fn(t, &o); err != nil {
			return err
		}
		t.putOp(o)
		return nil
	})
}

// ErrState is a step an op is not at.
var ErrState = errors.New("任务状态不允许此操作")

// Begin records that an op of peer starts to run here, before it does.
func (s *Store) Begin(peer, id string) error {
	return s.change(opKey(true, peer, id), func(_ *tx, o *Op) error {
		if o.State != OpQueued {
			return ErrState
		}
		o.State = OpRunning
		return nil
	})
}

// Again puts an op a restart cut short back in line. Only for one that can
// run twice.
func (s *Store) Again(peer, id string) error {
	return s.change(opKey(true, peer, id), func(_ *tx, o *Op) error {
		if o.State != OpRunning {
			return ErrState
		}
		o.State = OpQueued
		return nil
	})
}

// Finish records the outcome of an op that ran here and queues it for the
// peer, in one step.
func (s *Store) Finish(peer, id string, res json.RawMessage, code int, why string) error {
	return s.update(func(t *tx) error {
		o, ok := t.op(true, peer, id)
		if !ok {
			return ErrNotFound
		}
		if o.State == OpDone {
			return ErrState
		}
		o.Result, o.Code, o.Error = res, code, why
		return t.finishIn(o)
	})
}

// Direct takes an op off the link because the device has no mailbox: the
// host makes the call itself, at most once, and gives the outcome to
// FinishDirect. It answers false for one already taken or ended.
func (s *Store) Direct(id string) (bool, error) {
	taken := false
	err := s.update(func(t *tx) error {
		o, ok := t.op(false, "", id)
		if !ok || o.State != OpQueued {
			return nil
		}
		for _, it := range t.s.links[o.Peer].queue {
			if it.Kind == itemOp && it.ID == id {
				t.void(o.Peer, it)
			}
		}
		o.State, taken = OpRunning, true
		t.putOp(o)
		return nil
	})
	return taken, err
}

// Redirect puts a Direct op a restart cut short back, to be taken again.
// Only for one that can run twice.
func (s *Store) Redirect(id string) error {
	return s.update(func(t *tx) error {
		o, ok := t.op(false, "", id)
		if !ok || o.State != OpRunning {
			return ErrState
		}
		o.State = OpQueued
		t.putOp(o)
		return t.send(o.Peer, itemOp, o.ID, Op{Method: o.Method, Lane: o.Lane, Params: o.Params})
	})
}

// FinishDirect is the outcome of a Direct call.
func (s *Store) FinishDirect(id string, res json.RawMessage, code int, why string) error {
	return s.update(func(t *tx) error {
		o, ok := t.op(false, "", id)
		if !ok {
			return ErrNotFound
		}
		if o.State != OpRunning {
			return ErrState
		}
		o.State, o.Ended, o.Result, o.Code, o.Error = OpDone, t.now, res, code, why
		t.putOp(o)
		return nil
	})
}

// Forget drops everything that waits for or runs for a device no longer
// paired.
func (s *Store) Forget(peer, why string) error {
	return s.update(func(t *tx) error {
		if t.s.links[peer] == nil {
			return nil
		}
		for _, o := range t.s.ops {
			if o.Peer == peer && o.State != OpDone && (!o.In || o.State == OpQueued) {
				o.State, o.Ended, o.Error, o.Code = OpDone, t.now, why, CodeUnpaired
				t.putOp(o)
			}
		}
		for _, m := range t.s.msgs {
			if to, _ := ParseAddr(m.To); to.Device == peer && m.Delivered.IsZero() && m.Error == "" {
				m.Error = why
				t.putMsg(m)
			}
		}
		t.putLink(linkState{Peer: peer, Removed: true})
		return nil
	})
}

// String is for logs.
func (f Frame) String() string {
	return fmt.Sprintf("epoch %d base %d items %d ack %d/%d", f.Epoch, f.Base, len(f.Items), f.AckEpoch, f.Ack)
}
