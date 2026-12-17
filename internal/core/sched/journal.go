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
	"time"
)

// One checksummed, newline-committed transaction includes state, run,
// dispatch and receipt. Only submit writes the opaque payload. Complete
// corrupt records are never skipped; only an unterminated tail is torn.
type record struct {
	Version       int
	Op, Key, Hash string
	Task          Task
	Limits        *Limits `json:",omitempty"`
}
type receipt struct {
	hash   string
	offset int64
	size   int
}

// Open takes an exclusive process lock on path until Close. The clock
// and retry policy apply to new mutations only; recorded times are final.
func Open(path string, opt Options) (*Scheduler, error) {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Lease <= 0 {
		opt.Lease = time.Minute
	}
	if opt.Backoff <= 0 {
		opt.Backoff = time.Second
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	s := &Scheduler{
		log: file, opt: opt, tasks: map[string]Task{}, receipts: map[string]receipt{},
		active: map[string]bool{}, charges: map[dayKey]map[string]bool{},
		last: map[string]uint64{}, subscribers: map[chan Event]bool{},
	}
	if err = lockJournal(file); err == nil {
		err = s.recover()
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return s, nil
}

func (s *Scheduler) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.log == nil {
		return nil
	}
	for c := range s.subscribers {
		delete(s.subscribers, c)
		close(c)
	}
	err := s.log.Close()
	s.log = nil
	s.err = os.ErrClosed
	return err
}

func decode(line []byte) (record, error) {
	var r record
	if len(line) < 11 || !bytes.Equal(line[:9], fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(line[9:len(line)-1]))) {
		return r, errors.New("调度日志校验失败")
	}
	err := json.Unmarshal(line[9:], &r)
	if err == nil && r.Version != 1 {
		err = errors.New("不支持的调度日志版本")
	}
	return r, err
}

func (s *Scheduler) recover() error {
	rd := bufio.NewReader(s.log)
	var offset int64
	for {
		line, err := rd.ReadBytes('\n')
		if err == io.EOF {
			if len(line) > 0 {
				if err = s.log.Truncate(offset); err != nil {
					return err
				}
				if err = s.log.Sync(); err != nil {
					return err
				}
			}
			_, err = s.log.Seek(offset, io.SeekStart)
			return err
		}
		if err != nil {
			return err
		}
		r, err := decode(line)
		if err != nil {
			return fmt.Errorf("offset %d: %w", offset, err)
		}
		s.apply(r, offset, len(line))
		offset += int64(len(line))
	}
}

func (s *Scheduler) apply(r record, offset int64, size int) {
	s.seq++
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
		k := dayKey{t.Bot, t.Runs[0].Started.Format(time.DateOnly)}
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
	r := record{Version: 1, Op: op, Key: key, Hash: hash}
	if err = fn(s.opt.Now(), &r); err != nil {
		return Task{}, err
	}
	if op != "submit" {
		r.Task.Payload = ""
	}
	body, err := json.Marshal(r)
	if err != nil {
		return Task{}, err
	}
	line := append(fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(body)), body...)
	line = append(line, '\n')
	offset, err := s.log.Seek(0, io.SeekCurrent)
	if err != nil {
		return Task{}, err
	}
	if _, err = s.log.Write(line); err == nil {
		err = s.log.Sync()
	}
	if err != nil {
		// Indeterminate commit: forbid a second append after a torn record.
		s.err = err
		return Task{}, err
	}
	s.apply(r, offset, len(line))
	t := s.tasks[r.Task.ID]
	s.emit(Event{Seq: s.seq, Op: op, ID: t.ID, Kind: t.Kind, State: t.State})
	return t.clone(), nil
}

// Event deliberately omits payloads, leases and results. Seq is a durable
// cursor except for transient pressure samples, which reuse the last Seq.
type Event struct {
	Seq                  uint64
	Op, ID, Kind, Reason string
	State                State
}

// Subscribe returns future events and an idempotent unsubscribe. Take a
// List/Queue snapshot after subscribing. On overflow the channel closes;
// resubscribe and refresh the snapshot. A slow UI never stalls workers.
func (s *Scheduler) Subscribe(buffer int) (<-chan Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := make(chan Event, max(1, buffer))
	if s.log == nil {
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
