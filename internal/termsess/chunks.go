package termsess

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Some Antigravity versions write a conversation as a series of files,
// logs/chunks/<kind>/chunk_N.jsonl, and no transcript.jsonl. Such a
// transcript's path is the series' folder; Tail reads the files one after
// another as if they were one.

// chunkNumber is the number a chunk's name ends with.
func chunkNumber(path string) int {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	n, _ := strconv.Atoi(stem[strings.LastIndexFunc(stem, func(r rune) bool { return r < '0' || r > '9' })+1:])
	return n
}

// SortChunks puts the files of a chunk series in order: chunk_2 precedes
// chunk_10.
func SortChunks(paths []string) {
	slices.SortStableFunc(paths, func(a, b string) int { return chunkNumber(a) - chunkNumber(b) })
}

// chunkFiles lists the series in dir, in order; symlinks are left out.
func chunkFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	SortChunks(out)
	return out, nil
}

// chunkSize is how long a chunk counts in the series: one that others
// follow ends its last line, with a newline or without.
func chunkSize(path string, last bool) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := fi.Size()
	if last || size == 0 {
		return size, nil
	}
	var end [1]byte
	if _, err := f.ReadAt(end[:], size-1); err != nil {
		return 0, err
	}
	if end[0] != '\n' {
		size++
	}
	return size, nil
}

// TranscriptSize is how many bytes the transcript at path holds, counted as
// Tail's positions are.
func TranscriptSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() {
		return fi.Size(), nil
	}
	files, err := chunkFiles(path)
	if err != nil {
		return 0, err
	}
	var total int64
	for i, f := range files {
		n, err := chunkSize(f, i == len(files)-1)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

type readChunk struct {
	path string
	size int64 // the file's
}

// chunkTail is a Tail's place in a chunk series.
type chunkTail struct {
	done []readChunk // read to their ends
	base int64       // what done adds up to
	cur  *Tail       // the chunk being read
}

func (c *chunkTail) offset() int64 {
	if c.cur == nil {
		return c.base
	}
	return c.base + c.cur.Offset()
}

func (c *chunkTail) consumed() int64 {
	if c.cur == nil {
		return c.base
	}
	return c.base + c.cur.Consumed()
}

// follows reports whether files still begins with what was read.
func (c *chunkTail) follows(files []string) bool {
	n := len(c.done)
	if c.cur != nil {
		n++
	}
	if len(files) < n {
		return false
	}
	for i, d := range c.done {
		if fi, err := os.Stat(d.path); files[i] != d.path || err != nil || fi.Size() != d.size {
			return false
		}
	}
	return c.cur == nil || files[len(c.done)] == c.cur.Path
}

func (c *chunkTail) read(dir string, final bool) (lines [][]byte, reset bool, err error) {
	files, err := chunkFiles(dir)
	if err != nil {
		return nil, false, err
	}
	if !c.follows(files) {
		reset = c.consumed() > 0
		*c = chunkTail{}
	}
	for from := c.consumed(); len(c.done) < len(files) && c.consumed()-from < maxRead; {
		path, last := files[len(c.done)], len(c.done) == len(files)-1
		if c.cur == nil {
			c.cur = &Tail{Path: path}
		}
		c.cur.Final = final || !last
		got, rewritten, err := c.cur.Read()
		if err != nil {
			return lines, reset, err
		}
		if rewritten {
			*c = chunkTail{}
			lines, reset, from = nil, true, 0
			continue
		}
		lines = append(lines, got...)
		if last {
			break
		}
		fi, err := os.Stat(path)
		if err != nil {
			return lines, reset, err
		}
		if c.cur.Consumed() < fi.Size() {
			continue // more of it, this read or the next
		}
		counted, err := chunkSize(path, false)
		if err != nil {
			return lines, reset, err
		}
		c.done = append(c.done, readChunk{path, fi.Size()})
		c.base += counted
		c.cur = nil
	}
	return lines, reset, nil
}
