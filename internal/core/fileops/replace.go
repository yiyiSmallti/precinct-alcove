package fileops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// ReplacePlan is a replacement worked out but not made: what the user is
// shown to confirm, and exactly what Apply then does.
type ReplacePlan struct {
	Files   []ReplaceFile
	Matches int

	root        *Root
	m           *matcher
	replacement string
	regex       bool
}

// ReplaceFile is one file a plan changes.
type ReplaceFile struct {
	Path    string
	RelPath string
	Matches int
	// The first line it changes.
	Line          int
	Before, After string

	sum [sha256.Size]byte
}

// ReplaceOutcome is what Apply did.
type ReplaceOutcome struct {
	Changed []string // paths
	Matches int
	Skipped []ReplaceSkip
	// Undo takes it back; nil when nothing changed.
	Undo *ReplaceUndo
}

// ReplaceSkip is a file Apply left alone and why.
type ReplaceSkip struct{ RelPath, Reason string }

// PlanReplace finds what replacing opts' matches with replacement changes.
// With Regex, $1 and ${name} in replacement are groups. Nothing is written.
func PlanReplace(ctx context.Context, opts SearchOptions, replacement string) (*ReplacePlan, error) {
	root, err := OpenRoot(opts.Root)
	if err != nil {
		return nil, err
	}
	res, err := Search(ctx, opts)
	if err != nil {
		return nil, err
	}
	if res.Truncated {
		return nil, errors.New("结果太多，没有全部列出来。先缩小搜索范围再替换")
	}
	// Ripgrep found the files; what is replaced in them is up to Go, so the
	// plan counts again.
	m, err := newMatcher(opts)
	if err != nil {
		return nil, err
	}
	p := &ReplacePlan{root: root, m: m, replacement: replacement, regex: opts.Regex}
	if opts.Regex {
		p.replacement = expandTemplate(m.re, replacement)
	}
	for _, f := range res.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		real, err := root.resolve(f.Path)
		if err != nil {
			continue
		}
		data, _, err := readText(real)
		if err != nil {
			continue
		}
		rf := ReplaceFile{Path: f.Path, RelPath: f.RelPath, sum: sha256.Sum256(data)}
		if _, rf.Matches, err = p.replace(data, &rf); err != nil {
			return nil, fmt.Errorf("%s：%w", f.RelPath, err)
		}
		if rf.Matches > 0 {
			p.Files = append(p.Files, rf)
			p.Matches += rf.Matches
		}
	}
	return p, nil
}

// Apply makes the replacement. A file that changed since the plan was made,
// or that busy gives a reason to leave alone, is skipped, as is one whose text
// could not be kept for Undo.
func (p *ReplacePlan) Apply(ctx context.Context, busy func(path string) string) ReplaceOutcome {
	var out ReplaceOutcome
	undo := &ReplaceUndo{root: p.root}
	for _, f := range p.Files {
		reason := ""
		if ctx.Err() != nil {
			reason = "已停止"
		} else if busy != nil {
			reason = busy(f.Path)
		}
		if reason == "" {
			if err := p.apply(f, undo); err != nil {
				reason = err.Error()
			}
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, ReplaceSkip{f.RelPath, reason})
			continue
		}
		out.Changed = append(out.Changed, f.Path)
		out.Matches += f.Matches
	}
	if undo.Files() > 0 {
		out.Undo = undo
	} else {
		undo.Forget()
	}
	return out
}

var errChangedSince = errors.New("搜索之后文件又改过")

func (p *ReplacePlan) apply(f ReplaceFile, undo *ReplaceUndo) error {
	real, err := p.root.resolve(f.Path)
	if err != nil {
		return err
	}
	data, info, err := readText(real)
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != f.sum {
		return errChangedSince
	}
	if info.Mode().Perm()&0o200 == 0 {
		return errors.New("文件是只读的")
	}
	b, n, err := p.replace(data, nil)
	if err != nil {
		return err
	}
	if n != f.Matches {
		return errChangedSince
	}
	kept, err := undo.keep(data)
	if err != nil {
		return errors.New("没能留下替换前的内容")
	}
	// It may have been saved by something else while the above was worked out.
	if err := rewrite(real, info, b, errChangedSince); err != nil {
		_ = os.Remove(kept)
		return err
	}
	undo.files = append(undo.files, replacedFile{path: f.Path, rel: f.RelPath, kept: kept, matches: f.Matches, after: sha256.Sum256(b)})
	return nil
}

// replace returns data with the matches replaced, and how many there were.
// It notes the first line changed in first.
func (p *ReplacePlan) replace(data []byte, first *ReplaceFile) ([]byte, int, error) {
	var out bytes.Buffer
	out.Grow(len(data))
	count := 0
	err := eachLine(data, func(n int, line, end []byte) error {
		locs, more := p.m.find(line, -1)
		if more {
			return errors.New("有一行里的结果太多，不能替换")
		}
		from := out.Len()
		at := 0
		for _, l := range locs {
			out.Write(line[at:l[0]])
			if p.regex {
				out.Write(p.m.re.Expand(nil, []byte(p.replacement), line, l))
			} else {
				out.WriteString(p.replacement)
			}
			at = l[1]
			if out.Len() > 4*maxSearchBytes {
				return errors.New("替换后文件会太大")
			}
		}
		out.Write(line[at:])
		if len(locs) > 0 && count == 0 && first != nil {
			l := locs[0]
			m := newMatch(string(line), n, l[0], l[1])
			first.Line, first.Before = n, m.Before+m.Text+m.After
			// The same place of the line as it will be.
			s := string(out.Bytes()[from:])
			start := min(l[0], len(s))
			m = newMatch(s, n, start, start)
			first.After = m.Before + m.After
		}
		count += len(locs)
		out.Write(end)
		return nil
	})
	return out.Bytes(), count, err
}

// expandTemplate turns a replacement as editors take it ($1, $12, $&, $$,
// ${name}) into one for Regexp.Expand, in which $1x is a group named "1x".
func expandTemplate(re *regexp.Regexp, s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			b.WriteByte(s[i])
			continue
		}
		rest := s[i+1:]
		switch {
		case strings.HasPrefix(rest, "$"):
			b.WriteString("$$")
			i++
			continue
		case strings.HasPrefix(rest, "&"):
			b.WriteString("${0}")
			i++
			continue
		case strings.HasPrefix(rest, "{"):
			if end := strings.IndexByte(rest, '}'); end > 1 {
				name := rest[1:end]
				n, err := strconv.Atoi(name)
				if err == nil && n <= re.NumSubexp() || re.SubexpIndex(name) > 0 {
					b.WriteString("${" + name + "}")
					i += end + 1
					continue
				}
			}
		default:
			digits := 0
			for digits < 2 && digits < len(rest) && isDigit(rest[digits]) {
				digits++
			}
			for ; digits > 0; digits-- {
				if n, _ := strconv.Atoi(rest[:digits]); n <= re.NumSubexp() {
					b.WriteString("${" + strconv.Itoa(n) + "}")
					break
				}
			}
			if digits > 0 {
				i += digits
				continue
			}
		}
		b.WriteString("$$")
	}
	return b.String()
}
