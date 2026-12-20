package mailbox

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// Options of a Store.
type Options struct {
	Now    func() time.Time
	Retain time.Duration // finished mail and work, 30 days by default
}

// compactAt is the journal size that first triggers compaction.
const compactAt = 4 << 20

// Store is the mail, the work and the links of one device. It is safe for
// concurrent use. A change is on disk before it is seen; readers never wait
// for the disk.
type Store struct {
	mu        sync.Mutex   // serializes changes, held while the disk works
	view      sync.RWMutex // guards what readers see; taken after mu
	opt       Options
	path      string
	log, lock *os.File
	offset    int64
	compactAt int64
	dirty     bool // the file may hold more than was applied
	salvaged  string

	msgs    map[string]Message
	ops     map[string]Op
	waits   map[string]Wait
	links   map[string]*link
	seq     uint64
	changed chan struct{}
	closed  bool
}

// linkState is the journaled part of a link to one peer.
type linkState struct {
	Peer  string `json:"peer"`
	Epoch int64  `json:"epoch"`
	// Next is the last number given out, Acked how far the peer has them,
	// Tried the highest that ever left: it may be there without an answer.
	Next    uint64 `json:"next,omitempty"`
	Acked   uint64 `json:"acked,omitempty"`
	Tried   uint64 `json:"tried,omitempty"`
	InEpoch int64  `json:"inEpoch,omitempty"`
	Through uint64 `json:"through,omitempty"`
	Removed bool   `json:"removed,omitempty"`
}

type link struct {
	linkState
	queue []Item // Acked < Seq <= Next
}

type outItem struct {
	Peer string `json:"peer"`
	Item Item   `json:"item"`
}

// record is one change: the new state of everything it touched.
type record struct {
	V    int         `json:"v"`
	Seq  uint64      `json:"seq"`
	Msg  []Message   `json:"msg,omitempty"`
	Op   []Op        `json:"op,omitempty"`
	Wait []Wait      `json:"wait,omitempty"`
	Link []linkState `json:"link,omitempty"`
	Out  []outItem   `json:"out,omitempty"`
}

func (r *record) empty() bool {
	return len(r.Msg)+len(r.Op)+len(r.Wait)+len(r.Link)+len(r.Out) == 0
}

// Open opens the journal at path for this process alone. A damaged one is
// kept beside it (Salvaged) and goes on from before the damage; its links
// start new epochs, so nothing sent later is taken for something old.
func Open(path string, opt Options) (*Store, error) {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Retain <= 0 {
		opt.Retain = 30 * 24 * time.Hour
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := sched.LockFile(path)
	if err != nil {
		return nil, err
	}
	s := &Store{opt: opt, path: path, lock: lock, compactAt: compactAt, changed: make(chan struct{}),
		msgs: map[string]Message{}, ops: map[string]Op{}, waits: map[string]Wait{}, links: map[string]*link{}}
	_ = os.Remove(path + ".tmp")
	if s.log, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		err = s.load()
	}
	if err == nil && s.offset > s.compactAt {
		err = s.compact()
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Salvaged is the copy of a damaged journal replaced by Open, or "".
func (s *Store) Salvaged() string { return s.salvaged }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.view.Lock()
	defer s.view.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	close(s.changed)
	var err error
	if s.log != nil {
		err = s.log.Close()
	}
	s.lock.Close()
	return err
}

// Changed is closed at the next change, or when the store closes. Take it
// before reading what to wait for.
func (s *Store) Changed() <-chan struct{} {
	s.view.RLock()
	defer s.view.RUnlock()
	return s.changed
}

func encode(r record) ([]byte, error) {
	r.V = 1
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return append(append(fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(body)), body...), '\n'), nil
}

func (s *Store) load() error {
	rd := bufio.NewReader(io.NewSectionReader(s.log, 0, 1<<62))
	damaged := false
	for {
		line, err := rd.ReadBytes('\n')
		if err == io.EOF {
			break // what is left of a write that did not finish
		}
		if err != nil {
			return err
		}
		var r record
		if len(line) < 11 || !bytes.Equal(line[:9], fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(line[9:len(line)-1]))) || json.Unmarshal(line[9:], &r) != nil {
			damaged = true
			break
		}
		if r.V != 1 {
			return errors.New("不支持的消息日志版本")
		}
		s.apply(r)
		s.offset += int64(len(line))
	}
	if damaged {
		if err := s.keepDamaged(); err != nil {
			return err
		}
	}
	if err := s.repair(); err != nil {
		return err
	}
	if !damaged {
		return nil
	}
	return s.update(func(t *tx) error {
		for _, peer := range slices.Sorted(maps.Keys(s.links)) {
			t.renumber(peer, 0)
			if err := t.recover(peer); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) keepDamaged() error {
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s.corrupt-%d", s.path, n)
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err = io.Copy(f, io.NewSectionReader(s.log, 0, 1<<62)); err == nil {
			err = f.Sync()
		}
		s.salvaged = name
		return errors.Join(err, f.Close())
	}
}

// repair drops what the file holds after the last applied record.
func (s *Store) repair() error {
	info, err := s.log.Stat()
	if err == nil && info.Size() < s.offset {
		err = errors.New("消息日志变短了")
	}
	if err == nil && info.Size() > s.offset {
		if err = s.log.Truncate(s.offset); err == nil {
			err = s.log.Sync()
		}
	}
	if err == nil {
		s.dirty = false
	}
	return err
}

func opKey(in bool, peer, id string) string {
	if in {
		return "in\x00" + peer + "\x00" + id
	}
	return "out\x00" + id
}

// apply takes a record into memory; view is held, or nobody reads yet.
func (s *Store) apply(r record) {
	s.seq = max(s.seq, r.Seq)
	for _, m := range r.Msg {
		s.msgs[m.ID] = m
	}
	for _, o := range r.Op {
		s.ops[opKey(o.In, o.Peer, o.ID)] = o
	}
	for _, w := range r.Wait {
		s.waits[w.ID] = w
	}
	for _, st := range r.Link {
		l := s.links[st.Peer]
		switch {
		case st.Removed:
			delete(s.links, st.Peer)
			continue
		case l == nil:
			l = &link{}
			s.links[st.Peer] = l
		case l.Epoch != st.Epoch:
			l.queue = nil
		}
		l.linkState = st
		n := 0
		for n < len(l.queue) && l.queue[n].Seq <= st.Acked {
			n++
		}
		l.queue = slices.Clone(l.queue[n:])
	}
	for _, o := range r.Out {
		l := s.links[o.Peer]
		if l == nil {
			continue
		}
		if i := slices.IndexFunc(l.queue, func(it Item) bool { return it.Seq == o.Item.Seq }); i >= 0 {
			l.queue[i] = o.Item
		} else {
			l.queue = append(l.queue, o.Item)
		}
	}
}

// tx collects one change. It reads its own writes.
type tx struct {
	s   *Store
	r   record
	now time.Time
}

func last[T any](list []T, match func(T) bool) (T, bool) {
	for i := len(list) - 1; i >= 0; i-- {
		if match(list[i]) {
			return list[i], true
		}
	}
	var zero T
	return zero, false
}

func put[T any](list []T, v T, match func(T) bool) []T {
	if i := slices.IndexFunc(list, match); i >= 0 {
		list[i] = v
		return list
	}
	return append(list, v)
}

func (t *tx) msg(id string) (Message, bool) {
	if m, ok := last(t.r.Msg, func(m Message) bool { return m.ID == id }); ok {
		return m, true
	}
	m, ok := t.s.msgs[id]
	return m, ok
}

func (t *tx) putMsg(m Message) {
	if m.Seq == 0 {
		t.r.Seq++
		m.Seq = t.r.Seq
	}
	t.r.Msg = put(t.r.Msg, m, func(x Message) bool { return x.ID == m.ID })
}

func (t *tx) op(in bool, peer, id string) (Op, bool) {
	k := opKey(in, peer, id)
	if o, ok := last(t.r.Op, func(o Op) bool { return opKey(o.In, o.Peer, o.ID) == k }); ok {
		return o, true
	}
	o, ok := t.s.ops[k]
	return o, ok
}

func (t *tx) putOp(o Op) {
	if o.Seq == 0 {
		t.r.Seq++
		o.Seq = t.r.Seq
	}
	k := opKey(o.In, o.Peer, o.ID)
	t.r.Op = put(t.r.Op, o, func(x Op) bool { return opKey(x.In, x.Peer, x.ID) == k })
}

func (t *tx) link(peer string) linkState {
	if l, ok := last(t.r.Link, func(l linkState) bool { return l.Peer == peer }); ok {
		return l
	}
	if l := t.s.links[peer]; l != nil {
		return l.linkState
	}
	return linkState{Peer: peer, Epoch: time.Now().UnixNano()}
}

func (t *tx) putLink(l linkState) {
	t.r.Link = put(t.r.Link, l, func(x linkState) bool { return x.Peer == l.Peer })
}

// send numbers an item for peer.
func (t *tx) send(peer, kind, id string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	l := t.link(peer)
	l.Next++
	t.putLink(l)
	t.r.Out = append(t.r.Out, outItem{peer, Item{Seq: l.Next, Kind: kind, ID: id, Body: raw}})
	return nil
}

// renumber starts a new epoch, newer than atLeast, with what still waits,
// after this device lost part of its journal: any of it may have left.
func (t *tx) renumber(peer string, atLeast int64) {
	t.requeue(peer, atLeast, nil)
	l := t.link(peer)
	l.Tried = l.Next
	t.putLink(l)
}

// requeue starts a new epoch without the items drop takes, and without
// voids: only there can a number go. It comes first in its change: items
// sent before it in the same one would keep their old numbers.
func (t *tx) requeue(peer string, atLeast int64, drop func(Item) bool) {
	l := t.link(peer)
	var queue []Item
	tried := uint64(0)
	if old := t.s.links[peer]; old != nil {
		for _, it := range old.queue {
			if it.Kind == itemVoid || drop != nil && drop(it) {
				continue
			}
			queue = append(queue, it)
			if it.Seq <= l.Tried {
				tried++
			}
		}
	}
	l.Epoch = max(time.Now().UnixNano(), l.Epoch+1, atLeast+1)
	l.Acked, l.Next, l.Tried = 0, uint64(len(queue)), tried
	t.putLink(l)
	for i, it := range queue {
		it.Seq = uint64(i + 1)
		t.r.Out = append(t.r.Out, outItem{peer, it})
	}
}

// update writes the change fn makes, then shows it. An error leaves
// everything as it was.
func (s *Store) update(fn func(*tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateLocked(fn)
}

func (s *Store) updateLocked(fn func(*tx) error) error {
	if s.closed {
		return os.ErrClosed
	}
	if s.dirty {
		if err := s.repair(); err != nil {
			return fmt.Errorf("%w：%w", ErrStorage, err)
		}
	}
	t := &tx{s: s, now: s.opt.Now().UTC()}
	t.r.Seq = s.seq
	if err := fn(t); err != nil {
		return err
	}
	if t.r.empty() {
		return nil
	}
	line, err := encode(t.r)
	if err != nil {
		return err
	}
	if _, err = s.log.WriteAt(line, s.offset); err == nil {
		err = s.log.Sync()
	}
	if err != nil {
		s.dirty = true
		return fmt.Errorf("%w：%w", ErrStorage, err)
	}
	s.view.Lock()
	s.offset += int64(len(line))
	s.apply(t.r)
	close(s.changed)
	s.changed = make(chan struct{})
	s.view.Unlock()
	if s.offset > s.compactAt && s.compact() != nil {
		s.compactAt = 2 * s.offset // committed either way; try again later
	}
	return nil
}

// compact replaces the journal by the present state, without what ended
// long ago. A crash leaves the old or the new file.
func (s *Store) compact() error {
	now := s.opt.Now()
	old := func(at time.Time, keep time.Duration) bool { return now.Sub(at) > keep }
	var recs []record
	links := record{Seq: s.seq}
	for _, peer := range slices.Sorted(maps.Keys(s.links)) {
		links.Link = append(links.Link, s.links[peer].linkState)
		for _, it := range s.links[peer].queue {
			links.Out = append(links.Out, outItem{peer, it})
		}
	}
	recs = append(recs, links)
	for id, m := range s.msgs {
		// A question holds its task until it is answered, however long.
		ended := !(m.Task != "" && m.Answered.IsZero() && m.Closed.IsZero()) && !m.Open() && (m.Error != "" || !m.Read.IsZero())
		if ended && old(m.Created, s.opt.Retain) || !(m.Asks() && m.Answered.IsZero() && m.Closed.IsZero()) && old(m.Created, 3*s.opt.Retain) {
			continue
		}
		recs = append(recs, record{Seq: s.seq, Msg: []Message{s.msgs[id]}})
	}
	for _, o := range s.ops {
		if o.State == OpDone && ((o.In || o.Settled) && old(o.Ended, s.opt.Retain) || old(o.Ended, 3*s.opt.Retain)) {
			continue
		}
		recs = append(recs, record{Seq: s.seq, Op: []Op{o}})
	}
	for _, w := range s.waits {
		if !w.Ended.IsZero() && old(w.Ended, s.opt.Retain) {
			continue
		}
		recs = append(recs, record{Seq: s.seq, Wait: []Wait{w}})
	}
	tmp, err := os.OpenFile(s.path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	out, size := bufio.NewWriter(tmp), int64(0)
	for _, r := range recs {
		var line []byte
		if line, err = encode(r); err == nil {
			_, err = out.Write(line)
			size += int64(len(line))
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = out.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		os.Remove(s.path + ".tmp")
		return err
	}
	// Windows renames over no open file. A refused rename leaves the old
	// journal, which is as good.
	s.log.Close()
	renamed := os.Rename(s.path+".tmp", s.path)
	if s.log, err = os.OpenFile(s.path, os.O_RDWR|os.O_CREATE, 0o600); err != nil {
		// The next change tries again, and says so if it still cannot.
		s.dirty = true
		return err
	}
	if renamed != nil {
		os.Remove(s.path + ".tmp")
		return renamed
	}
	s.view.Lock()
	defer s.view.Unlock()
	s.offset = size
	s.msgs, s.ops, s.waits, s.links = map[string]Message{}, map[string]Op{}, map[string]Wait{}, map[string]*link{}
	for _, r := range recs {
		s.apply(r)
	}
	s.compactAt = max(compactAt, 2*s.offset)
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Get returns a message.
func (s *Store) Get(id string) (Message, bool) {
	s.view.RLock()
	defer s.view.RUnlock()
	m, ok := s.msgs[id]
	return m, ok
}

// Messages are the messages match takes (nil takes all), oldest first.
func (s *Store) Messages(match func(Message) bool) []Message {
	s.view.RLock()
	defer s.view.RUnlock()
	var out []Message
	for _, m := range s.msgs {
		if match == nil || match(m) {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b Message) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

// Waiting are the messages for someone on this device not handed over yet,
// oldest first.
func (s *Store) Waiting() []Message {
	return s.Messages(func(m Message) bool {
		return m.Delivered.IsZero() && m.Error == "" && m.Closed.IsZero() && local(m.To)
	})
}

func local(addr string) bool {
	a, err := ParseAddr(addr)
	return err == nil && a.Device == ""
}

// Ops are the ops match takes (nil takes all), oldest first.
func (s *Store) Ops(match func(Op) bool) []Op {
	s.view.RLock()
	defer s.view.RUnlock()
	var out []Op
	for _, o := range s.ops {
		if match == nil || match(o) {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b Op) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

// Op is an op this device asked for.
func (s *Store) Op(id string) (Op, bool) {
	s.view.RLock()
	defer s.view.RUnlock()
	o, ok := s.ops[opKey(false, "", id)]
	return o, ok
}

// Waits are the waits not over yet, oldest first.
func (s *Store) Waits() []Wait {
	s.view.RLock()
	defer s.view.RUnlock()
	var out []Wait
	for _, w := range s.waits {
		if w.Ended.IsZero() {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b Wait) int { return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID)) })
	return out
}

// Waited is when owner was last told that ref ended: what ref reported
// until then is no news. Zero when it never waited for ref.
func (s *Store) Waited(owner, ref string) time.Time {
	s.view.RLock()
	defer s.view.RUnlock()
	var at time.Time
	for _, w := range s.waits {
		if w.Owner == owner && w.Ended.After(at) && slices.Contains(w.Tasks, ref) {
			at = w.Ended
		}
	}
	return at
}

// PeerLoad is what a link still has to do.
type PeerLoad struct {
	Queued   int // items the peer has not confirmed
	Ops      int // those of them that are work
	Awaiting int // ops without an outcome
}

// Peers are the devices there is a link to.
func (s *Store) Peers() map[string]PeerLoad {
	s.view.RLock()
	defer s.view.RUnlock()
	out := map[string]PeerLoad{}
	for p, l := range s.links {
		load := PeerLoad{Queued: len(l.queue)}
		for _, it := range l.queue {
			if it.Kind == itemOp {
				load.Ops++
			}
		}
		out[p] = load
	}
	for _, o := range s.ops {
		if !o.In && o.State != OpDone {
			l := out[o.Peer]
			l.Awaiting++
			out[o.Peer] = l
		}
	}
	return out
}
