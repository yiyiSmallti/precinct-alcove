package fileops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	DefaultMaxSearchResults = 2000
	DefaultMaxSearchBytes   = 5 << 20 // 5 MiB, matching Orca
	MaxSearchInputBytes     = 8192
	maxContextRunes         = 500
)

// SearchOptions configures a workspace full-text search or replace.
type SearchOptions struct {
	Root          string
	Query         string
	Regex         bool
	CaseSensitive bool
	WholeWord     bool
	Include       string // comma-separated include globs
	Exclude       string // comma-separated exclude globs
	MaxResults    int    // default DefaultMaxSearchResults
	MaxFileSize   int64  // default DefaultMaxSearchBytes
	UseFallback   bool   // force pure-Go engine (mainly for testing)
}

// SearchMatch is a single match inside a file.
type SearchMatch struct {
	Line       int    // 1-based line number
	Column     int    // 1-based byte column within the original line
	MatchLen   int    // matched byte length
	LineText   string // line preview (trimmed/clamped for long lines)
	MatchText  string // exact matched substring
	PreviewCol int    // 0-based byte offset of MatchText within LineText
}

// SearchFileResult groups all matches within one file.
type SearchFileResult struct {
	Path    string // absolute path
	RelPath string // slash-separated path relative to Root
	Matches []SearchMatch
}

// SearchResult is the outcome of a workspace text search.
type SearchResult struct {
	Files        []SearchFileResult
	TotalMatches int
	Truncated    bool
	Engine       string // "rg" or "go"
}

// ReplacePreview summarizes what ReplaceAll or ReplaceInFile will modify,
// shown to the user before confirming replacement.
type ReplacePreview struct {
	Files       int
	Matches     int
	Truncated   bool
	FileSummary []ReplaceFileSummary
}

// ReplaceFileSummary is one file's match count in a replace preview.
type ReplaceFileSummary struct {
	Path    string
	RelPath string
	Matches int
}

// ReplaceOutcome reports what was written to disk.
type ReplaceOutcome struct {
	FilesChanged    int
	MatchesReplaced int
	ChangedPaths    []string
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

// Search runs a full-text search under opts.Root, preferring ripgrep when
// available and falling back to a pure-Go scanner otherwise.
func Search(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	if err := validateSearchOpts(&opts); err != nil {
		return SearchResult{}, err
	}
	if !opts.UseFallback {
		if rgPath := FindRipgrep(); rgPath != "" {
			res, err := searchWithRG(ctx, rgPath, opts)
			if err == nil {
				return res, nil
			}
			// If regex syntax failed in rg, return the regex error directly rather
			// than silently hiding it behind a fallback.
			if opts.Regex && isRegexErr(err) {
				return SearchResult{}, err
			}
			// If context was canceled, propagate cancellation.
			if ctx.Err() != nil {
				return SearchResult{}, ctx.Err()
			}
		}
	}
	return searchWithGo(ctx, opts)
}

func validateSearchOpts(opts *SearchOptions) error {
	if opts.Root == "" {
		return errors.New("未指定搜索目录")
	}
	if opts.Query == "" {
		return errors.New("搜索词不能为空")
	}
	if len(opts.Query) > MaxSearchInputBytes || len(opts.Include) > MaxSearchInputBytes || len(opts.Exclude) > MaxSearchInputBytes {
		return errors.New("搜索条件过长（最多 8 KiB）")
	}
	if opts.MaxResults <= 0 {
		opts.MaxResults = DefaultMaxSearchResults
	}
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = DefaultMaxSearchBytes
	}
	return nil
}

func isRegexErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "regex") || strings.Contains(msg, "syntax") || strings.Contains(msg, "unclosed")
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

func buildRGSearchArgs(opts SearchOptions) []string {
	args := []string{
		"--no-config",
		"--json",
		"--hidden",
		"--max-filesize", fmt.Sprintf("%d", opts.MaxFileSize),
	}
	if !opts.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if opts.WholeWord {
		args = append(args, "--word-regexp")
	}
	if !opts.Regex {
		args = append(args, "--fixed-strings")
	} else if shouldUseRGCRLF(opts.Query) {
		args = append(args, "--crlf")
	}
	for _, g := range RGIncludeGlobs(opts.Include) {
		args = append(args, "--glob", g)
	}
	for _, g := range RGExcludeGlobs(opts.Exclude) {
		args = append(args, "--glob", g)
	}
	// Always exclude VCS metadata last so broad includes cannot re-include it.
	args = append(args, "--glob", "!{.git,.jj}")
	args = append(args, "--", opts.Query, ".")
	return args
}

type rgEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type rgMatchData struct {
	Path struct {
		Text string `json:"text"`
	} `json:"path"`
	Lines struct {
		Text string `json:"text"`
	} `json:"lines"`
	LineNumber int `json:"line_number"`
	Submatches []struct {
		Match struct {
			Text string `json:"text"`
		} `json:"match"`
		Start int `json:"start"`
		End   int `json:"end"`
	} `json:"submatches"`
}

func searchWithRG(ctx context.Context, rgPath string, opts SearchOptions) (SearchResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, rgPath, buildRGSearchArgs(opts)...)
	cmd.Dir = opts.Root
	hideConsoleWindow(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return SearchResult{}, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return SearchResult{}, err
	}

	byRel := map[string]*SearchFileResult{}
	total := 0
	truncated := false

	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(line) > 0 {
			var ev rgEvent
			if json.Unmarshal(line, &ev) == nil && ev.Type == "match" {
				var md rgMatchData
				if json.Unmarshal(ev.Data, &md) == nil && md.Path.Text != "" {
					rel := filepath.ToSlash(filepath.Clean(md.Path.Text))
					rel = strings.TrimPrefix(rel, "./")
					if rel == "" || rel == "." {
						continue
					}
					rawLine := strings.TrimRight(md.Lines.Text, "\r\n")
					fr := byRel[rel]
					if fr == nil {
						fr = &SearchFileResult{
							Path:    filepath.Join(opts.Root, filepath.FromSlash(rel)),
							RelPath: rel,
						}
						byRel[rel] = fr
					}
					for _, sm := range md.Submatches {
						if total >= opts.MaxResults {
							truncated = true
							cancel()
							break
						}
						preview, pCol := clampLineContext(rawLine, sm.Start, sm.End)
						fr.Matches = append(fr.Matches, SearchMatch{
							Line:       md.LineNumber,
							Column:     sm.Start + 1,
							MatchLen:   max(0, sm.End-sm.Start),
							LineText:   preview,
							MatchText:  sm.Match.Text,
							PreviewCol: pCol,
						})
						total++
					}
				}
			}
		}
		if truncated {
			_, _ = io.Copy(io.Discard, reader)
			break
		}
		if rerr != nil {
			break
		}
	}

	waitErr := cmd.Wait()
	if !truncated && waitErr != nil {
		if ctx.Err() != nil {
			return SearchResult{}, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code := exitErr.ExitCode()
			switch code {
			case 1:
				// No matches found.
			case 2:
				// Tolerate per-path permission/missing errors if stderr has no syntax error.
				msg := strings.TrimSpace(stderr.String())
				if strings.Contains(strings.ToLower(msg), "regex") {
					return SearchResult{}, fmt.Errorf("正则表达式无效：%s", firstLine(msg))
				}
				if total == 0 && msg != "" && !isTolerableRGStderr(msg) {
					return SearchResult{}, errors.New(firstLine(msg))
				}
			default:
				if total == 0 {
					return SearchResult{}, waitErr
				}
				truncated = true
			}
		} else if total == 0 {
			return SearchResult{}, waitErr
		}
	}

	files := make([]SearchFileResult, 0, len(byRel))
	for _, fr := range byRel {
		files = append(files, *fr)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })

	return SearchResult{
		Files:        files,
		TotalMatches: total,
		Truncated:    truncated,
		Engine:       "rg",
	}, nil
}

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

func compileSearchRegexp(opts SearchOptions) (*regexp.Regexp, error) {
	pat := opts.Query
	if !opts.Regex {
		pat = regexp.QuoteMeta(pat)
	}
	if opts.WholeWord {
		// Apply word boundaries around the expression.
		pat = `\b(?:` + pat + `)\b`
	}
	if !opts.CaseSensitive {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("正则表达式无效：%w", err)
	}
	return re, nil
}

func searchWithGo(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	re, err := compileSearchRegexp(opts)
	if err != nil {
		return SearchResult{}, err
	}

	var files []SearchFileResult
	total := 0
	truncated := false
	hasInclude := len(SplitGlobs(opts.Include)) > 0
	hasExclude := len(SplitGlobs(opts.Exclude)) > 0

	errStop := errors.New("stop")
	walkErr := filepath.WalkDir(opts.Root, func(p string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil {
			return nil // tolerate unreadable subtrees
		}
		name := d.Name()
		if d.IsDir() {
			if p != opts.Root && (name == ".git" || name == ".jj" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(opts.Root, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if hasInclude && !MatchGlobs(opts.Include, relSlash) {
			return nil
		}
		if hasExclude && MatchGlobs(opts.Exclude, relSlash) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > opts.MaxFileSize {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || isBinaryData(data) {
			return nil
		}

		matches, hitLimit := scanBytesMatches(data, re, opts.MaxResults-total)
		if len(matches) > 0 {
			files = append(files, SearchFileResult{
				Path:    p,
				RelPath: relSlash,
				Matches: matches,
			})
			total += len(matches)
		}
		if hitLimit || total >= opts.MaxResults {
			truncated = true
			return errStop
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStop) {
		return SearchResult{}, walkErr
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })
	return SearchResult{
		Files:        files,
		TotalMatches: total,
		Truncated:    truncated,
		Engine:       "go",
	}, nil
}

func scanBytesMatches(data []byte, re *regexp.Regexp, budget int) ([]SearchMatch, bool) {
	if budget <= 0 {
		return nil, true
	}
	var out []SearchMatch
	lineNum := 0
	offset := 0
	for offset <= len(data) {
		lineNum++
		nl := bytes.IndexByte(data[offset:], '\n')
		var lineBytes []byte
		if nl < 0 {
			lineBytes = data[offset:]
			offset = len(data) + 1
		} else {
			lineBytes = data[offset : offset+nl]
			offset += nl + 1
		}
		lineBytes = bytes.TrimSuffix(lineBytes, []byte{'\r'})
		if len(lineBytes) == 0 {
			continue
		}
		locs := re.FindAllIndex(lineBytes, -1)
		if len(locs) == 0 {
			continue
		}
		lineStr := string(lineBytes)
		for _, loc := range locs {
			if len(out) >= budget {
				return out, true
			}
			preview, pCol := clampLineContext(lineStr, loc[0], loc[1])
			out = append(out, SearchMatch{
				Line:       lineNum,
				Column:     loc[0] + 1,
				MatchLen:   loc[1] - loc[0],
				LineText:   preview,
				MatchText:  lineStr[loc[0]:loc[1]],
				PreviewCol: pCol,
			})
		}
	}
	return out, false
}

// isBinaryData reports whether data appears to be binary (contains a NUL byte
// within its first 8 KiB).
func isBinaryData(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

// clampLineContext returns a preview of line centered around [start, end)
// capped to maxContextRunes so minified files stay readable.
func clampLineContext(line string, start, end int) (string, int) {
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	if end > len(line) {
		end = len(line)
	}
	if utf8.RuneCountInString(line) <= maxContextRunes {
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		leadBytes := len(line) - len(trimmed)
		pCol := start - leadBytes
		if pCol < 0 {
			pCol = 0
		}
		return trimmed, pCol
	}

	// Find rune window around match.
	ctxBefore := 80
	ctxAfter := maxContextRunes - ctxBefore
	bStart := start
	for i := 0; i < ctxBefore && bStart > 0; i++ {
		_, sz := utf8.DecodeLastRuneInString(line[:bStart])
		bStart -= sz
	}
	bEnd := end
	for i := 0; i < ctxAfter && bEnd < len(line); i++ {
		_, sz := utf8.DecodeRuneInString(line[bEnd:])
		bEnd += sz
	}
	prefix := ""
	if bStart > 0 {
		prefix = "…"
	}
	suffix := ""
	if bEnd < len(line) {
		suffix = "…"
	}
	return prefix + line[bStart:bEnd] + suffix, len(prefix) + (start - bStart)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// PreviewReplace computes the exact files and match counts that ReplaceAll
// would affect, for user confirmation before mutating disk.
func PreviewReplace(ctx context.Context, opts SearchOptions) (ReplacePreview, error) {
	res, err := Search(ctx, opts)
	if err != nil {
		return ReplacePreview{}, err
	}
	p := ReplacePreview{
		Files:       len(res.Files),
		Matches:     res.TotalMatches,
		Truncated:   res.Truncated,
		FileSummary: make([]ReplaceFileSummary, 0, len(res.Files)),
	}
	for _, f := range res.Files {
		p.FileSummary = append(p.FileSummary, ReplaceFileSummary{
			Path:    f.Path,
			RelPath: f.RelPath,
			Matches: len(f.Matches),
		})
	}
	return p, nil
}

// ReplaceAll replaces all matching occurrences across files found by opts,
// writing each modified file atomically and preserving file mode & symlinks.
func ReplaceAll(ctx context.Context, opts SearchOptions, replacement string) (ReplaceOutcome, error) {
	re, err := compileSearchRegexp(opts)
	if err != nil {
		return ReplaceOutcome{}, err
	}
	res, err := Search(ctx, opts)
	if err != nil {
		return ReplaceOutcome{}, err
	}
	var out ReplaceOutcome
	for _, f := range res.Files {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if !withinRoot(opts.Root, f.Path) {
			continue
		}
		n, err := replaceInPath(f.Path, re, opts.Regex, replacement)
		if err != nil {
			return out, fmt.Errorf("替换 %s 失败：%w", f.RelPath, err)
		}
		if n > 0 {
			out.FilesChanged++
			out.MatchesReplaced += n
			out.ChangedPaths = append(out.ChangedPaths, f.Path)
		}
	}
	return out, nil
}

// ReplaceInFile replaces all matches of opts inside a single file under opts.Root.
func ReplaceInFile(opts SearchOptions, absPath, replacement string) (int, error) {
	if err := validateSearchOpts(&opts); err != nil {
		return 0, err
	}
	if !withinRoot(opts.Root, absPath) {
		return 0, errors.New("目标文件不在工作区目录内")
	}
	re, err := compileSearchRegexp(opts)
	if err != nil {
		return 0, err
	}
	return replaceInPath(absPath, re, opts.Regex, replacement)
}

func replaceInPath(path string, re *regexp.Regexp, regexMode bool, replacement string) (int, error) {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "" {
		target = resolved
	}
	info, err := os.Stat(target)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return 0, err
	}
	if isBinaryData(data) {
		return 0, nil
	}

	// Replace line by line so regex anchors (^/$) behave consistently with search.
	var out bytes.Buffer
	out.Grow(len(data))
	count := 0
	offset := 0
	for offset < len(data) {
		nl := bytes.IndexByte(data[offset:], '\n')
		var line []byte
		var eol []byte
		if nl < 0 {
			line = data[offset:]
			offset = len(data)
		} else {
			line = data[offset : offset+nl]
			eol = []byte{'\n'}
			offset += nl + 1
		}
		if bytes.HasSuffix(line, []byte{'\r'}) {
			line = line[:len(line)-1]
			eol = append([]byte{'\r'}, eol...)
		}
		locs := re.FindAllIndex(line, -1)
		if len(locs) == 0 {
			out.Write(line)
			out.Write(eol)
			continue
		}
		count += len(locs)
		var replaced []byte
		if regexMode {
			replaced = re.ReplaceAll(line, []byte(replacement))
		} else {
			replaced = re.ReplaceAllLiteral(line, []byte(replacement))
		}
		out.Write(replaced)
		out.Write(eol)
	}
	if count == 0 {
		return 0, nil
	}
	if err := fsutil.WriteFile(target, out.Bytes(), info.Mode().Perm()); err != nil {
		return 0, err
	}
	return count, nil
}
