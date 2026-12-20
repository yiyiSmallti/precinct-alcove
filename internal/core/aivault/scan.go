package aivault

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Scanner is used by one background worker at a time. A scan publishes an
// immutable snapshot, so searches over the previous one can run concurrently.
type Scanner struct {
	Home, DataDir string
	Env           func(string) string
	Skip          []string // agents whose sessions are left out
	cache         map[string]cached
}
type cached struct {
	info     os.FileInfo
	wal      os.FileInfo
	rows     []Session
	stored   []string // every session id in an OpenCode database
	metadata object
	state    *transcript
	boundary [32]byte
	offset   int64
}
type scan struct {
	*Scanner
	ctx      context.Context
	next     map[string]cached
	sessions map[string]Session
	hidden   map[string]bool
	stored   map[string]bool // OpenCode ids its databases hold, listed or not
	issues   []error
}

func (sc *Scanner) Scan(ctx context.Context) ([]Session, error) {
	if !filepath.IsAbs(sc.Home) {
		return nil, errors.New("找不到本机用户目录")
	}
	x := &scan{Scanner: sc, ctx: ctx, next: map[string]cached{}, sessions: map[string]Session{}, stored: map[string]bool{}}
	if sc.DataDir != "" {
		if err := fsutil.ReadJSON(removedPath(sc.DataDir), &x.hidden); err != nil {
			return nil, fmt.Errorf("读取已移除的记录：%w", err)
		}
	}
	x.discover()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sc.cache = x.next
	out := make([]Session, 0, len(x.sessions))
	for _, s := range x.sessions {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Session) int {
		if c := b.Updated.Compare(a.Updated); c != 0 {
			return c
		}
		if c := strings.Compare(a.Agent, b.Agent); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if n := len(x.issues); n > 0 {
		return out, fmt.Errorf("%d 处记录未能读取，首个错误：%w", n, x.issues[0])
	}
	return out, nil
}

func (x *scan) publish(s Session) {
	if s.ID == "" || len(s.Messages) == 0 && s.Title == "" {
		return
	}
	key := s.Key()
	if x.hidden[key] || slices.Contains(x.Skip, s.Agent) {
		return
	}
	s.Dir = localDir(s.Dir)
	if s.Title == "" {
		for _, m := range s.Messages {
			if m.User {
				s.Title = m.Text
				break
			}
		}
	}
	s.Title = first(s.Title, s.ID)
	if len(s.Title) > 1024 {
		s.Title = strings.ToValidUTF8(s.Title[:1024], "")
	}
	s.Title = strings.Join(strings.Fields(s.Title), " ")
	if r := []rune(s.Title); len(r) > 100 {
		s.Title = string(r[:100]) + "…"
	}
	old, ok := x.sessions[key]
	if !ok || s.Updated.After(old.Updated) || s.Updated.Equal(old.Updated) && len(s.Messages) > len(old.Messages) {
		x.sessions[key] = s
	}
}
func (x *scan) issue(err error) {
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		x.issues = append(x.issues, err)
	}
}

// Only expand expected directories. Ignore symlinks below agent roots and
// never construct paths from transcript fields.
func (x *scan) match(root, pattern string, visit func(string)) {
	if x.ctx.Err() != nil {
		return
	}
	name, rest, _ := strings.Cut(pattern, "/")
	if !strings.Contains(name, "*") {
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if err != nil {
			x.issue(err)
			return
		}
		if rest == "" && info.Mode().IsRegular() {
			visit(path)
		}
		if rest != "" && info.IsDir() {
			x.match(path, rest, visit)
		}
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		x.issue(err)
		return
	}
	for _, entry := range entries {
		if x.ctx.Err() != nil {
			return
		}
		ok, _ := filepath.Match(name, entry.Name())
		if !ok {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if rest == "" && entry.Type().IsRegular() {
			visit(path)
		}
		if rest != "" && entry.IsDir() {
			x.match(path, rest, visit)
		}
	}
}

func unchanged(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

var sessionUUID = regexp.MustCompile(`(?i)[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (x *scan) read(agent, path, id string) []Session {
	if slices.Contains(x.Skip, agent) {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		x.issue(err)
		return nil
	}
	db := strings.HasSuffix(path, ".db")
	var wal os.FileInfo
	if db {
		wal, _ = os.Lstat(path + "-wal")
	}
	old := x.cache[path]
	if unchanged(info, old.info) && unchanged(wal, old.wal) {
		x.next[path] = old
		x.store(old.stored)
		return old.rows
	}
	c := cached{info: info, wal: wal}
	if db {
		c.rows, c.stored, err = database(x.ctx, agent, path, wal != nil)
	} else {
		if id == "" {
			id = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".zst"), ".jsonl"), ".json")
			if agent == "codex" || agent == "gemini" || agent == "cursor-agent" {
				id = first(sessionUUID.FindString(id), id)
			}
		}
		err = c.parse(x.ctx, Session{Agent: agent, ID: id, Path: path}, old)
	}
	if err != nil {
		x.issue(fmt.Errorf("%s：%w", filepath.Base(path), err))
		return nil
	}
	x.next[path] = c
	x.store(c.stored)
	return c.rows
}
func (x *scan) store(ids []string) {
	for _, id := range ids {
		x.stored[id] = true
	}
}

const maxLine = 16 << 20

func lines(ctx context.Context, r io.Reader, visit func([]byte)) (int64, error) {
	rd := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	var offset, complete int64
	var oversized bool
	for ctx.Err() == nil {
		part, err := rd.ReadSlice('\n')
		offset += int64(len(part))
		oversized = oversized || len(line)+len(part) > maxLine
		if err == bufio.ErrBufferFull {
			if !oversized {
				line = append(line, part...)
			}
			continue
		}
		if !oversized && len(part)+len(line) > 0 {
			if len(line) > 0 {
				part = append(line, part...)
			}
			visit(part)
		}
		if err == io.EOF {
			return complete, nil
		}
		if err != nil {
			return complete, err
		}
		complete = offset
		line = nil
		oversized = false
	}
	return offset, ctx.Err()
}

// Check both ends of the previous prefix before trusting an append. A
// truncated or replaced log must not inherit messages from an earlier run.
func boundary(f *os.File, n int64) ([32]byte, error) {
	var b [2048]byte
	size := min(n, 1024)
	if _, err := f.ReadAt(b[:size], 0); err != nil {
		return [32]byte{}, err
	}
	_, err := f.ReadAt(b[1024:1024+size], n-size)
	return sha256.Sum256(b[:]), err
}

func (c *cached) parse(ctx context.Context, s Session, old cached) error {
	f, err := os.Open(s.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	size := c.info.Size()
	p := transcript{Session: s}
	if strings.HasSuffix(s.Path, ".json") {
		if size > 128<<20 {
			return errors.New("会话超过 128 MiB")
		}
		b, err := io.ReadAll(io.LimitReader(f, size))
		if err != nil {
			return err
		}
		if o := decode(b); o != nil {
			p.consume(o)
		} else {
			return errors.New("会话格式无法识别")
		}
	} else {
		compressed := strings.HasSuffix(s.Path, ".zst")
		if old.state != nil && old.offset > 0 && size > old.offset && os.SameFile(c.info, old.info) {
			if sum, e := boundary(f, old.offset); e == nil && sum == old.boundary {
				p = *old.state
				p.Messages = slices.Clip(p.Messages)
				p.pending = slices.Clip(p.pending)
				c.offset = old.offset
			}
		}
		var rd io.Reader = io.NewSectionReader(f, c.offset, size-c.offset)
		if compressed {
			z, err := zstd.NewReader(rd, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
			if err != nil {
				return err
			}
			defer z.Close()
			rd = z
		}
		n, err := lines(ctx, rd, func(b []byte) {
			if p.skip {
				return
			}
			// Most rollout bytes are tool results. Skip those before allocating
			// their decoded contents, including base64 screenshots.
			if s.Agent == "codex" && bytes.HasPrefix(b, []byte(`{"timestamp":`)) {
				head := b[:min(160, len(b))]
				if bytes.Contains(head, []byte(`"payload":{"type":"function_call_output"`)) || bytes.Contains(head, []byte(`"payload":{"type":"custom_tool_call_output"`)) {
					return
				}
			}
			if o := decode(b); o != nil {
				p.consume(o)
			}
		})
		if err != nil {
			return err
		}
		c.offset += n
		// A final JSON value without a newline can still be displayed. Re-read
		// on growth so an incomplete record cannot be lost or counted twice.
		if !compressed && c.offset == size {
			c.boundary, err = boundary(f, size)
			if err != nil {
				return err
			}
			state := p
			c.state = &state
		}
	}
	if p.skip {
		return nil
	}
	p.flush()
	if p.Updated.IsZero() {
		p.Updated = c.info.ModTime()
	}
	c.rows = []Session{p.Session}
	return nil
}
