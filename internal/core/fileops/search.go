package fileops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxSearchResults = 2000
	maxSearchBytes   = 5 << 20 // per file, as Orca
	maxSearchInput   = 8192
	// What a result shows of a long line, in bytes around the match.
	previewBefore = 80
	previewAfter  = 240
	// At most this many matches are looked at in one line, which a file
	// without line ends could have millions of.
	maxLineMatches = 20000
)

// SearchOptions is what to find, and where.
type SearchOptions struct {
	Root          string
	Within        string // a file or folder below Root, with slashes, or ""
	Query         string
	Regex         bool
	CaseSensitive bool
	WholeWord     bool
	Include       string // globs apart by commas
	Exclude       string
	MaxResults    int
	// noRipgrep uses the search written in Go even where rg is installed.
	noRipgrep bool
}

// SearchMatch is one match.
type SearchMatch struct {
	Line, Column int // from 1, the column in bytes
	// The line around the match, shortened when it is long.
	Before, Text, After string
}

// SearchFile is the matches in one file.
type SearchFile struct {
	Path    string // absolute
	RelPath string // from Root, with slashes
	Matches []SearchMatch
}

// SearchResult is what a search found, by path.
type SearchResult struct {
	Files     []SearchFile
	Total     int
	Truncated bool
	Engine    string // "rg" or "go"
}

// FindRipgrep returns the path to the ripgrep executable, or "" if unavailable.
func FindRipgrep() string {
	if p, err := exec.LookPath("rg"); err == nil && p != "" {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/opt/homebrew/bin/rg",
			"/usr/local/bin/rg",
			"/opt/local/bin/rg",
		}
	case "windows":
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			candidates = append(candidates,
				filepath.Join(local, "Microsoft", "WinGet", "Links", "rg.exe"),
				filepath.Join(local, "Programs", "ripgrep", "rg.exe"),
			)
		}
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates,
				filepath.Join(home, ".cargo", "bin", "rg.exe"),
				filepath.Join(home, "scoop", "shims", "rg.exe"),
			)
		}
	default:
		candidates = []string{"/usr/bin/rg", "/usr/local/bin/rg"}
	}
	if home, err := os.UserHomeDir(); err == nil && runtime.GOOS != "windows" {
		candidates = append(candidates,
			filepath.Join(home, ".cargo", "bin", "rg"),
			filepath.Join(home, ".local", "bin", "rg"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// Search finds opts.Query in the files under opts.Root, with ripgrep where it
// is installed. Files Git ignores are left out.
func Search(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	m, err := prepareSearch(&opts)
	if err != nil {
		return SearchResult{}, err
	}
	if !opts.noRipgrep {
		if rg := FindRipgrep(); rg != "" {
			res, err := searchWithRG(ctx, rg, opts)
			if !errors.Is(err, errNoRipgrep) {
				return res, err
			}
		}
	}
	if m == nil {
		return SearchResult{}, errors.New("正则表达式写得不对")
	}
	return searchWithGo(ctx, opts, m)
}

// prepareSearch checks opts and compiles the query. Ripgrep takes some
// expressions Go does not, so the matcher is nil for those.
func prepareSearch(opts *SearchOptions) (*matcher, error) {
	if opts.Root == "" {
		return nil, errors.New("没有可以搜索的文件夹")
	}
	if opts.Query == "" {
		return nil, errors.New("搜索词不能为空")
	}
	if len(opts.Query) > maxSearchInput || len(opts.Include) > maxSearchInput || len(opts.Exclude) > maxSearchInput {
		return nil, errors.New("搜索条件太长了")
	}
	if strings.ContainsAny(opts.Query, "\n\r") {
		return nil, errors.New("搜索词只能有一行")
	}
	if opts.Within != "" && (!filepath.IsLocal(filepath.FromSlash(opts.Within))) {
		return nil, ErrOutside
	}
	if opts.MaxResults <= 0 {
		opts.MaxResults = maxSearchResults
	}
	m, err := newMatcher(*opts)
	if err != nil && (opts.noRipgrep || FindRipgrep() == "") {
		return nil, err
	}
	return m, nil
}

// shouldUseRGCRLF matches Orca's CRLF regex rule: add --crlf when a regex
// contains '$' without explicit CR or multiline-off anchors.
func shouldUseRGCRLF(query string) bool {
	if !strings.Contains(query, "$") {
		return false
	}
	for _, forbid := range []string{`\r`, `(?-m)`, `\z`, `\x0d`, `\u000d`, `\U0000000d`} {
		if strings.Contains(strings.ToLower(query), strings.ToLower(forbid)) {
			return false
		}
	}
	return true
}

// rgIncludeFile writes the include globs as an ignore file of everything else,
// "" when there are none. Ripgrep lets a --glob bring back what .gitignore
// leaves out; an ignore file it is told of gives way to .gitignore instead.
func rgIncludeFile(include string) (string, error) {
	globs := RGIncludeGlobs(include)
	if len(globs) == 0 {
		return "", nil
	}
	f, err := os.CreateTemp("", "alcove-search-*")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString("*\n!*/\n!" + strings.Join(globs, "\n!") + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// rgSearchArgs is the command line for opts; includeFile is rgIncludeFile's.
func rgSearchArgs(opts SearchOptions, includeFile string) []string {
	args := []string{"--no-config", "--json", "--hidden", "--max-filesize", fmt.Sprint(maxSearchBytes)}
	if !opts.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if !opts.Regex {
		args = append(args, "--fixed-strings")
	} else if shouldUseRGCRLF(opts.Query) {
		args = append(args, "--crlf")
	}
	if includeFile != "" {
		args = append(args, "--ignore-file", includeFile)
	}
	for _, g := range RGExcludeGlobs(opts.Exclude) {
		args = append(args, "--glob", g)
	}
	args = append(args, "--glob", "!{.git,.jj}")
	return append(args, "--", opts.Query, "./"+opts.Within)
}

// rgText is text in ripgrep's output: in base64 when it is not UTF-8.
type rgText struct {
	Text  *string `json:"text"`
	Bytes string  `json:"bytes"`
}

func (t rgText) String() string {
	if t.Text != nil {
		return *t.Text
	}
	b, _ := base64.StdEncoding.DecodeString(t.Bytes)
	return string(b)
}

type rgEvent struct {
	Type string `json:"type"`
	Data struct {
		Path       rgText `json:"path"`
		Lines      rgText `json:"lines"`
		LineNumber int    `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

// errNoRipgrep is that ripgrep itself would not run.
var errNoRipgrep = errors.New("ripgrep did not run")

func searchWithRG(ctx context.Context, rg string, opts SearchOptions) (SearchResult, error) {
	includeFile, err := rgIncludeFile(opts.Include)
	if err != nil {
		return SearchResult{}, errNoRipgrep
	}
	if includeFile != "" {
		defer os.Remove(includeFile)
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(run, rg, rgSearchArgs(opts, includeFile)...)
	cmd.Dir = opts.Root
	cmd.WaitDelay = time.Second
	hideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return SearchResult{}, errNoRipgrep
	}
	stderr := &headBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return SearchResult{}, errNoRipgrep
	}

	byRel := map[string]*SearchFile{}
	res := SearchResult{Engine: "rg"}
	reader := bufio.NewReaderSize(stdout, 64<<10)
	for !res.Truncated {
		line, rerr := reader.ReadBytes('\n')
		var ev rgEvent
		if len(line) > 0 && json.Unmarshal(line, &ev) == nil && ev.Type == "match" {
			rel := path.Clean(filepath.ToSlash(ev.Data.Path.String()))
			// A "!name" in .gitignore has ripgrep pass over the include, and
			// so does naming the file to search in.
			if includeFile != "" && !MatchGlobs(opts.Include, rel) {
				continue
			}
			text := strings.TrimRight(ev.Data.Lines.String(), "\r\n")
			for _, sm := range ev.Data.Submatches {
				if sm.Start < 0 || sm.End > len(text) || sm.End <= sm.Start || opts.WholeWord && !isWhole(text, sm.Start, sm.End) {
					continue
				}
				if res.Total >= opts.MaxResults {
					res.Truncated = true
					break
				}
				f := byRel[rel]
				if f == nil {
					f = &SearchFile{Path: filepath.Join(opts.Root, filepath.FromSlash(rel)), RelPath: rel}
					byRel[rel] = f
				}
				f.Matches = append(f.Matches, newMatch(text, ev.Data.LineNumber, sm.Start, sm.End))
				res.Total++
			}
		}
		if rerr != nil {
			break
		}
	}
	if res.Truncated {
		cancel()
		_, _ = io.Copy(io.Discard, reader)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return SearchResult{}, ctx.Err()
	}
	// A bad include is only a warning to ripgrep.
	if msg := stderr.String(); res.Total == 0 && strings.Contains(msg, badGlob) {
		return SearchResult{}, rgConditionError(msg)
	}
	if err != nil && !res.Truncated {
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 1: // nothing found
		case errors.As(err, &exit) && exit.ExitCode() == 2:
			// Files it could not read are no failure; a condition it could
			// not make out is.
			if msg := strings.TrimSpace(stderr.String()); res.Total == 0 && !isTolerableRGStderr(msg) {
				return SearchResult{}, rgConditionError(msg)
			}
		case res.Total == 0:
			return SearchResult{}, errNoRipgrep
		default:
			res.Truncated = true
		}
	}
	for _, f := range byRel {
		res.Files = append(res.Files, *f)
	}
	sort.Slice(res.Files, func(i, j int) bool { return res.Files[i].RelPath < res.Files[j].RelPath })
	return res, nil
}

const badGlob = "error parsing glob"

func rgConditionError(msg string) error {
	// Without the name of the include file.
	if i := strings.Index(msg, badGlob); i >= 0 {
		msg = msg[i:]
	}
	if strings.Contains(strings.ToLower(msg), "glob") {
		return errors.New("包含或排除的写法不对：" + firstLine(strings.TrimPrefix(msg, "rg: ")))
	}
	if strings.Contains(strings.ToLower(msg), "regex") {
		lines := strings.Split(msg, "\n")
		return errors.New("正则表达式写得不对：" + strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "error: "))
	}
	return errors.New("搜索没有完成：" + firstLine(strings.TrimPrefix(msg, "rg: ")))
}

// headBuffer keeps the first 8 KB written to it.
type headBuffer struct{ b bytes.Buffer }

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := 8<<10 - h.b.Len(); room > 0 {
		h.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (h *headBuffer) String() string { return h.b.String() }

func isTolerableRGStderr(stderr string) bool {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "rg: .:") {
			return false
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "permission denied") ||
			strings.Contains(lower, "no such file") ||
			strings.Contains(lower, "os error 1") ||
			strings.Contains(lower, "os error 2") ||
			strings.Contains(lower, "os error 13") ||
			strings.Contains(lower, "os error 1920") {
			continue
		}
		return false
	}
	return true
}

// matcher finds a query in lines.
type matcher struct {
	re    *regexp.Regexp
	whole bool
}

func newMatcher(opts SearchOptions) (*matcher, error) {
	pat := opts.Query
	if !opts.Regex {
		pat = regexp.QuoteMeta(pat)
	}
	if !opts.CaseSensitive {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("正则表达式写得不对：%w", err)
	}
	return &matcher{re: re, whole: opts.WholeWord}, nil
}

// find returns up to limit matches in line, each with its groups, and whether
// there are more. An empty match is none.
func (m *matcher) find(line []byte, limit int) (locs [][]int, more bool) {
	all := m.re.FindAllSubmatchIndex(line, maxLineMatches)
	more = len(all) == maxLineMatches
	for _, l := range all {
		if l[1] == l[0] || m.whole && !isWhole(line, l[0], l[1]) {
			continue
		}
		if len(locs) == limit {
			return locs, true
		}
		locs = append(locs, l)
	}
	return locs, more
}

// isWhole reports whether the match at [start, end) is not part of a longer
// word. Letters of every script make words, unlike with \b, which knows only
// ASCII in Go.
func isWhole[T string | []byte](line T, start, end int) bool {
	before := string(line[max(0, start-utf8.UTFMax):start])
	after := string(line[end:min(len(line), end+utf8.UTFMax)])
	match := line[start:end]
	first, _ := utf8.DecodeRuneInString(string(match[:min(len(match), utf8.UTFMax)]))
	last, _ := utf8.DecodeLastRuneInString(string(match[max(0, len(match)-utf8.UTFMax):]))
	prev, n := utf8.DecodeLastRuneInString(before)
	next, k := utf8.DecodeRuneInString(after)
	return !(n > 0 && isWord(prev) && isWord(first)) && !(k > 0 && isWord(last) && isWord(next))
}

func isWord(r rune) bool {
	return r == '_' || r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
}

func searchWithGo(ctx context.Context, opts SearchOptions, m *matcher) (SearchResult, error) {
	files, cut, err := listFiles(ctx, opts.Root, maxListedFiles, false)
	if err != nil {
		return SearchResult{}, err
	}
	sort.Strings(files)
	res := SearchResult{Engine: "go", Truncated: cut}
	include, exclude := len(SplitGlobs(opts.Include)) > 0, len(SplitGlobs(opts.Exclude)) > 0
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return SearchResult{}, err
		}
		if opts.Within != "" && rel != opts.Within && !strings.HasPrefix(rel, opts.Within+"/") {
			continue
		}
		if include && !MatchGlobs(opts.Include, rel) || exclude && MatchGlobs(opts.Exclude, rel) {
			continue
		}
		p := filepath.Join(opts.Root, filepath.FromSlash(rel))
		data, _, err := readText(p)
		if err != nil {
			continue // unreadable, too large or not text
		}
		matches, more, err := matchData(ctx, data, m, opts.MaxResults-res.Total)
		if err != nil {
			return SearchResult{}, err
		}
		if len(matches) > 0 {
			res.Files = append(res.Files, SearchFile{Path: p, RelPath: rel, Matches: matches})
			res.Total += len(matches)
		}
		if more {
			res.Truncated = true
			break
		}
	}
	return res, nil
}

var errNotText = errors.New("不是文本文件")

// readText reads a regular file that a search looks into.
func readText(p string) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errNotText
	}
	if info.Size() > maxSearchBytes {
		return nil, nil, errors.New("文件太大")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, err
	}
	if isBinaryData(data) {
		return nil, nil, errNotText
	}
	return data, info, nil
}

// eachLine calls f with every line of data, its number and its line end.
func eachLine(data []byte, f func(n int, line, end []byte) error) error {
	for n := 1; len(data) > 0; n++ {
		line, end := data, data[len(data):]
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, end, data = data[:i], data[i:i+1], data[i+1:]
			if i > 0 && line[i-1] == '\r' {
				line, end = line[:i-1], []byte("\r\n")
			}
		} else {
			data = nil
		}
		if err := f(n, line, end); err != nil {
			return err
		}
	}
	return nil
}

var errStop = errors.New("stop")

func matchData(ctx context.Context, data []byte, m *matcher, limit int) (out []SearchMatch, more bool, err error) {
	err = eachLine(data, func(n int, line, _ []byte) error {
		if n%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if len(line) == 0 {
			return nil
		}
		locs, cut := m.find(line, limit-len(out))
		if len(locs) > 0 {
			text := string(line)
			for _, l := range locs {
				out = append(out, newMatch(text, n, l[0], l[1]))
			}
		}
		if cut {
			more = true
			return errStop
		}
		return nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return out, more, err
}

// newMatch is the match at [start, end) of line. It costs the same however
// long the line is, and keeps none of it alive.
func newMatch(line string, n, start, end int) SearchMatch {
	before, text, after := line[:start], line[start:end], line[end:]
	head, tail := "", ""
	if len(before) > previewBefore {
		i := len(before) - previewBefore
		for i < len(before) && !utf8.RuneStart(before[i]) {
			i++
		}
		before, head = before[i:], "…"
	}
	if len(text) > previewAfter {
		text, after, tail = cutText(text, previewAfter), "", "…"
	}
	if len(after) > previewAfter {
		after, tail = cutText(after, previewAfter), "…"
	}
	if head == "" {
		before = strings.TrimLeft(before, " \t")
	}
	return SearchMatch{Line: n, Column: start + 1, Before: head + clean(before), Text: clean(text), After: clean(after) + tail}
}

// cutText returns about the first n bytes of s, whole runes of them.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(strings.Clone(s), "\uFFFD"), "\t", " ")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
