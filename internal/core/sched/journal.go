package sched

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// One checksummed, newline-committed transaction includes state, run,
// dispatch and receipt. Only submit writes the opaque payload. Complete
// corrupt records are never skipped; only an unterminated tail is torn.
type record struct {
	Version       int
	Seq           uint64 // strictly increasing, with gaps after compaction
	Op, Key, Hash string
	Task          Task
	Limits        *Limits `json:",omitempty"`
}
type receipt struct {
	hash   string
	offset int64
	size   int
}

// ErrCorrupt is a complete record that fails its checksum or order. The
// journal is left untouched; Salvage keeps the part before it.
var ErrCorrupt = errors.New("调度日志已损坏")

// ErrReadOnly answers every mutation of a View.
var ErrReadOnly = errors.New("调度日志以只读方式打开")

// compactAt is the journal size that first triggers compaction.
const compactAt = 4 << 20

// Open takes an exclusive process lock on path until Close. The clock
// and retry policy apply to new mutations only; recorded times are final.
func Open(path string, opt Options) (*Scheduler, error) {
	s := newScheduler(path, opt)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lock, err := lockPath(path)
	if err != nil {
		return nil, err
	}
	s.lock = lock
	// A compaction that did not finish left the journal itself intact.
	_ = os.Remove(path + ".tmp")
	if s.log, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600); err == nil {
		syncDir(path)
		if _, err = s.load(); err == nil {
			err = s.dropTail()
		}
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

// View reads a journal another process may be writing, for a command line:
// it takes no lock, changes nothing, and Refresh catches up. Transient
// pressure is known only to the owner, so Queue reasons omit it.
func View(path string, opt Options) (*Scheduler, error) {
	s := newScheduler(path, opt)
	s.err = ErrReadOnly
	if _, err := s.Refresh(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Refresh applies what the owner appended since the last call to a View
// and returns it as events. A compacted journal is read again in full;
// Seq keeps its events from repeating.
func (s *Scheduler) Refresh() ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != ErrReadOnly {
		return nil, ErrState
	}
	// Keep no handle between calls: Windows would refuse the owner's rename.
	file, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	s.log = file
	defer func() { s.log = nil }()
	if s.seen == nil || !os.SameFile(s.seen, info) || info.Size() < s.offset {
		last := s.seq
		s.reset()
		events, err := s.load()
		if err == nil {
			s.seen = info
		}
		return slices.DeleteFunc(events, func(e Event) bool { return e.Seq <= last }), err
	}
	return s.load()
}

func newScheduler(path string, opt Options) *Scheduler {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Lease <= 0 {
		opt.Lease = time.Minute
	}
	if opt.Backoff <= 0 {
		opt.Backoff = time.Second
	}
	if opt.Retain <= 0 {
		opt.Retain = 30 * 24 * time.Hour
	}
	// Daily card quotas are rebuilt from today's claims.
	opt.Retain = max(opt.Retain, 48*time.Hour)
	s := &Scheduler{path: path, opt: opt, compactAt: compactAt, subscribers: map[chan Event]bool{}}
	s.reset()
	return s
}

func (s *Scheduler) reset() {
	s.tasks, s.receipts = map[string]Task{}, map[string]receipt{}
	s.active, s.charges = map[string]bool{}, map[dayKey]map[string]bool{}
	s.last, s.limits = map[string]uint64{}, Limits{}
	s.seq, s.offset = 0, 0
}

// The lock is a file of its own, so that compaction can replace the
// journal without a moment in which another process could take it.
func lockPath(path string) (*os.File, error) {
	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockJournal(lock); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// syncDir makes a create or rename durable. Windows has no directory sync.
func syncDir(path string) {
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func (s *Scheduler) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.subscribers {
		delete(s.subscribers, c)
		close(c)
	}
	var err error
	if s.log != nil {
		err = s.log.Close()
		s.log = nil
	}
	if s.lock != nil {
		s.lock.Close()
		s.lock = nil
	}
	s.err = os.ErrClosed
	return err
}

func decode(line []byte) (record, error) {
	var r record
	if len(line) < 11 || !bytes.Equal(line[:9], fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(line[9:len(line)-1]))) {
		return r, fmt.Errorf("%w：校验失败", ErrCorrupt)
	}
	err := json.Unmarshal(line[9:], &r)
	if err == nil && r.Version != 1 {
		err = errors.New("不支持的调度日志版本")
	}
	return r, err
}

func encode(r record) ([]byte, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	line := append(fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(body)), body...)
	return append(line, '\n'), nil
}

// scan calls fn for each complete record from offset; a torn tail ends it.
func scan(f *os.File, offset int64, fn func(r record, line []byte, offset int64) error) error {
	rd := bufio.NewReader(io.NewSectionReader(f, offset, 1<<62))
	for {
		line, err := rd.ReadBytes('\n')
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		r, err := decode(line)
		if err == nil {
			err = fn(r, line, offset)
		}
		if err != nil {
			return fmt.Errorf("offset %d: %w", offset, err)
		}
		offset += int64(len(line))
	}
}

// load applies the complete records after s.offset.
func (s *Scheduler) load() ([]Event, error) {
	var events []Event
	err := scan(s.log, s.offset, func(r record, line []byte, offset int64) error {
		if r.Seq <= s.seq {
			return fmt.Errorf("%w：顺序错误", ErrCorrupt)
		}
		s.apply(r, offset, len(line))
		events = append(events, eventOf(r))
		return nil
	})
	return events, err
}

func (s *Scheduler) dropTail() error {
	info, err := s.log.Stat()
	if err != nil || info.Size() == s.offset {
		return err
	}
	if err = s.log.Truncate(s.offset); err != nil {
		return err
	}
	return s.log.Sync()
}

// Salvage is for a journal Open refused with ErrCorrupt: the whole file is
// kept beside it as backup, and the records before the damage become the
// journal again. Work recorded after the damage is in the backup only.
func Salvage(path string) (backup string, err error) {
	lock, err := lockPath(path)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	var good int64
	var seq uint64
	_ = scan(src, 0, func(r record, line []byte, offset int64) error {
		if r.Seq <= seq {
			return ErrCorrupt
		}
		seq, good = r.Seq, offset+int64(len(line))
		return nil
	})
	write := func(path string, flag int, r io.Reader) error {
		f, err := os.OpenFile(path, flag, 0600)
		if err != nil {
			return err
		}
		if _, err = io.Copy(f, r); err == nil {
			err = f.Sync()
		}
		return errors.Join(err, f.Close())
	}
	for n := 1; ; n++ {
		backup = fmt.Sprintf("%s.corrupt-%d", path, n)
		if err = write(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, io.NewSectionReader(src, 0, 1<<62)); !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if err = write(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, io.NewSectionReader(src, 0, good)); err != nil {
		return "", err
	}
	src.Close()
	if err = os.Rename(path+".tmp", path); err != nil {
		return "", err
	}
	syncDir(path)
	return backup, nil
}

// retained is every task compaction keeps: unfinished ones, those waiting
// for a person, recent ones, and whatever a kept task depends on.
func (s *Scheduler) retained() map[string]bool {
	keep := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if !keep[id] {
			keep[id] = true
			for _, dep := range s.tasks[id].DependsOn {
				visit(dep)
			}
		}
	}
	after := s.opt.Now().Add(-s.opt.Retain)
	for id, t := range s.tasks {
		if s.active[id] || t.State == Human || t.Updated.After(after) {
			visit(id)
		}
	}
	return keep
}

// compact replaces the journal by one without long finished tasks, pure
// lease renewals and superseded limits; their receipts go with them. Every
// other receipt still replays. A crash leaves the old or the new file,
// never a mix. s.err is set only if the journal cannot be opened again.
func (s *Scheduler) compact() error {
	keep := s.retained()
	newest, limits, tokens := map[string]uint64{}, uint64(0), map[string]int{}
	err := scan(s.log, 0, func(r record, _ []byte, _ int64) error {
		if r.Limits != nil {
			limits = r.Seq
		} else {
			newest[r.Task.ID] = r.Seq
		}
		return nil
	})
	if err != nil {
		return err
	}
	tmp, err := os.OpenFile(s.path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	out := bufio.NewWriter(tmp)
	err = scan(s.log, 0, func(r record, line []byte, _ int64) error {
		id := r.Task.ID
		switch {
		case r.Limits != nil:
			if r.Seq != limits {
				return nil
			}
		case !keep[id]:
			return nil
		case r.Op == "heartbeat" && r.Seq != newest[id] && r.Task.Tokens == tokens[id]:
			return nil
		}
		tokens[id] = r.Task.Tokens
		_, err := out.Write(line)
		return err
	})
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
	// Windows renames over no open file, so the journal closes first. A
	// refused rename (a scanner holding it) reopens the old one.
	s.log.Close()
	if err = os.Rename(s.path+".tmp", s.path); err != nil {
		os.Remove(s.path + ".tmp")
	}
	syncDir(s.path)
	if s.log, err = os.OpenFile(s.path, os.O_RDWR, 0600); err != nil {
		s.log, s.err = nil, err
		return err
	}
	seq := s.seq
	s.reset()
	if _, err = s.load(); err != nil {
		s.err = err
		return err
	}
	// The newest record may have belonged to a dropped task.
	s.seq = max(s.seq, seq)
	s.compactAt = max(compactAt, 2*s.offset)
	return nil
}

func (s *Scheduler) apply(r record, offset int64, size int) {
	s.seq, s.offset = r.Seq, offset+int64(size)
	s.receipts[r.Key] = receipt{r.Hash, offset, size}
	if r.Limits != nil {
		s.limits = *r.Limits
		return
	}
	t := r.Task
	if r.Op != "submit" {
		t.Payload = s.tasks[t.ID].Payload
	}
	s.tasks[t.ID] = t
	if t.State == Running || t.State == Queued {
		s.active[t.ID] = true
	} else {
		delete(s.active, t.ID)
	}
	if r.Op == "claim" && t.Card != "" && len(t.Runs) == 1 {
		k := dayKey{t.Bot, t.Runs[0].Started.Local().Format(time.DateOnly)}
		if s.charges[k] == nil {
			s.charges[k] = map[string]bool{}
		}
		s.charges[k][t.Card] = true
	}
	if r.Op == "claim" {
		s.last[group(t)] = s.seq
	}
}

func (s *Scheduler) change(key, op, id string, args any, fn func(*Task, time.Time) error) (Task, error) {
	return s.write(key, op, []any{id, args}, func(now time.Time, r *record) error {
		t, ok := s.tasks[id]
		if !ok {
			return ErrInvalid
		}
		r.Task = t.clone()
		return fn(&r.Task, now)
	})
}

func (s *Scheduler) write(key, op string, args any, fn func(time.Time, *record) error) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return Task{}, s.err
	}
	if key == "" {
		return Task{}, ErrInvalid
	}
	input, err := json.Marshal([]any{op, args})
	if err != nil {
		return Task{}, err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(input))
	if old, ok := s.receipts[key]; ok {
		if old.hash != hash {
			return Task{}, ErrConflict
		}
		line := make([]byte, old.size)
		if _, err = s.log.ReadAt(line, old.offset); err != nil {
			return Task{}, err
		}
		r, err := decode(line)
		if err != nil {
			return Task{}, err
		}
		r.Task.Payload = s.tasks[r.Task.ID].Payload
		return r.Task, nil
	}
	r := record{Version: 1, Seq: s.seq + 1, Op: op, Key: key, Hash: hash}
	now := s.opt.Now()
	if err = fn(now, &r); err != nil {
		return Task{}, err
	}
	if r.Limits == nil {
		r.Task.Updated = now
	}
	if op != "submit" {
		r.Task.Payload = ""
	}
	line, err := encode(r)
	if err != nil {
		return Task{}, err
	}
	offset := s.offset
	if _, err = s.log.WriteAt(line, offset); err == nil {
		err = s.log.Sync()
	}
	if err != nil {
		// Indeterminate commit: forbid a second append after a torn record.
		s.err = err
		return Task{}, err
	}
	s.apply(r, offset, len(line))
	t := s.tasks[r.Task.ID].clone()
	s.emit(eventOf(r))
	if s.offset > s.compactAt && s.compact() != nil {
		// This mutation is committed either way. Try again later; a journal
		// that could not be reopened has set s.err for the next one.
		s.compactAt = 2 * s.offset
	}
	return t, nil
}

func eventOf(r record) Event {
	return Event{Seq: r.Seq, Op: r.Op, ID: r.Task.ID, Kind: r.Task.Kind, State: r.Task.State, At: r.Task.Updated}
}

// Event deliberately omits payloads, leases and results. Seq is a durable
// cursor except for transient pressure samples, which reuse the last Seq.
type Event struct {
	Seq                  uint64
	Op, ID, Kind, Reason string
	State                State
	At                   time.Time
}

// Subscribe returns future events and an idempotent unsubscribe. Take a
// List/Queue snapshot after subscribing. On overflow the channel closes;
// resubscribe and refresh the snapshot. A slow UI never stalls workers.
func (s *Scheduler) Subscribe(buffer int) (<-chan Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := make(chan Event, max(1, buffer))
	if s.err == os.ErrClosed || s.err == ErrReadOnly {
		close(c)
	} else {
		s.subscribers[c] = true
	}
	return c, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.subscribers[c] {
			delete(s.subscribers, c)
			close(c)
		}
	}
}
func (s *Scheduler) emit(e Event) {
	for c := range s.subscribers {
		select {
		case c <- e:
		default:
			delete(s.subscribers, c)
			close(c)
		}
	}
}
