package githistory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

const (
	maxBlameFileBytes = 2 << 20
	maxBlameCache     = 16
	maxBlameLines     = 50000
)

var blameRecordHeaderRe = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64}) \d+ (\d+) (\d+)$`)

type cachedHeadBlame struct {
	kind      BlameKind
	headOID   string
	headLines []string
	commits   []BlameCommit
	// lineCommit maps 0-based HEAD line index -> commit index (-1 if unknown).
	lineCommit []int
}

type blameCacheStore struct {
	mu      sync.Mutex
	entries map[string]*cachedHeadBlame
	order   []string
}

var headBlameCache = &blameCacheStore{entries: map[string]*cachedHeadBlame{}}

func (c *blameCacheStore) get(key string) (*cachedHeadBlame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v, ok
}

func (c *blameCacheStore) set(key string, val *cachedHeadBlame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists {
		if len(c.order) >= maxBlameCache {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, evict)
		}
		c.order = append(c.order, key)
	}
	c.entries[key] = val
}

type headInfo struct {
	oid       string
	commonDir string
	prefix    string
	shallow   bool
}

func resolveBlameHead(ctx context.Context, fileDir string) (*headInfo, bool) {
	out, _, err := runGit(ctx, fileDir, []string{
		"rev-parse",
		"--git-common-dir",
		"--show-prefix",
		"--is-shallow-repository",
		"--verify",
		"--quiet",
		"HEAD^{commit}",
	}, runOpts{})
	if err != nil {
		return nil, false
	}
	clean := strings.ReplaceAll(string(out), "\r", "")
	clean = strings.TrimSuffix(clean, "\n")
	lines := strings.Split(clean, "\n")
	if len(lines) < 4 {
		return nil, false
	}
	commonDir, prefix, shallowStr, oid := lines[0], lines[1], lines[2], lines[3]
	if commonDir == "" || !IsFullOID(oid) {
		return nil, false
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(fileDir, commonDir)
	}
	return &headInfo{
		oid:       oid,
		commonDir: filepath.Clean(commonDir),
		prefix:    prefix,
		shallow:   shallowStr == "true",
	}, true
}

func runBlameIncremental(ctx context.Context, fileDir, fileName, oid string, noGlobalConfig bool) (string, bool, error) {
	var extraEnv []string
	if noGlobalConfig {
		extraEnv = []string{"GIT_CONFIG_GLOBAL=" + nullDevice}
	}
	out, stderr, err := runGit(ctx, fileDir, []string{
		"blame",
		"--encoding=UTF-8",
		"--root",
		"--incremental",
		"--no-textconv",
		oid,
		"--",
		fileName,
	}, runOpts{extraEnv: extraEnv, maxBytes: 16 << 20})
	if err != nil {
		if err == errOutputTooLarge {
			return "", true, nil
		}
		if !noGlobalConfig && strings.Contains(string(stderr), "could not open object name list") {
			return runBlameIncremental(ctx, fileDir, fileName, oid, true)
		}
		return "", false, err
	}
	return string(out), false, nil
}

// ParseBlameIncremental parses `git blame --incremental` output into deduplicated commits
// and a 0-based line -> commitIndex slice.
func ParseBlameIncremental(output string) ([]BlameCommit, []int) {
	type span struct {
		start, count, commitIdx int
	}
	var commits []BlameCommit
	idxByOID := map[string]int{}
	var spans []span
	curIdx := -1
	curStart := 0
	curCount := 0
	maxLine := 0

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if curIdx < 0 {
			m := blameRecordHeaderRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			oid := m[1]
			idx, ok := idxByOID[oid]
			if !ok {
				idx = len(commits)
				idxByOID[oid] = idx
				commits = append(commits, BlameCommit{
					OID:      oid,
					ShortOID: ShortHash(oid),
				})
			}
			curIdx = idx
			curStart, _ = strconv.Atoi(m[2])
			curCount, _ = strconv.Atoi(m[3])
			if curStart < 1 || curCount < 1 || curStart > maxBlameLines || curCount > maxBlameLines-curStart+1 {
				return nil, nil
			}
			continue
		}
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "author":
			commits[curIdx].Author = val
		case "author-mail":
			commits[curIdx].AuthorEmail = strings.TrimSuffix(strings.TrimPrefix(val, "<"), ">")
		case "author-time":
			if secs, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
				commits[curIdx].AuthorTime = secs
			}
		case "summary":
			commits[curIdx].Summary = val
		case "filename":
			spans = append(spans, span{start: curStart, count: curCount, commitIdx: curIdx})
			if end := curStart + curCount - 1; end > maxLine {
				maxLine = end
			}
			curIdx = -1
		}
	}

	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	lineCommit := make([]int, maxLine)
	for i := range lineCommit {
		lineCommit[i] = -1
	}
	for _, sp := range spans {
		for l := sp.start; l < sp.start+sp.count; l++ {
			if l >= 1 && l <= len(lineCommit) {
				lineCommit[l-1] = sp.commitIdx
			}
		}
	}
	return commits, lineCommit
}

// SplitBlameLines splits text into logical lines, stripping a leading UTF-8 BOM,
// a single trailing newline, and trailing CRs so CRLF checkouts do not read as edits.
func SplitBlameLines(text string) []string {
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	if text == "" {
		return nil
	}
	text = strings.TrimSuffix(text, "\n")
	raw := strings.Split(text, "\n")
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
	}
	return raw
}

// MapBufferLinesToHead maps each 0-based line in bufferLines to its corresponding 0-based
// line index in headLines, or -1 if the line was added or modified since HEAD.
func MapBufferLinesToHead(headLines, bufferLines []string) []int {
	mapping := make([]int, len(bufferLines))
	for i := range mapping {
		mapping[i] = -1
	}
	if len(bufferLines) == 0 {
		return mapping
	}
	if len(headLines) == 0 {
		return mapping
	}
	// Fast path when identical.
	if len(headLines) == len(bufferLines) {
		same := true
		for i := range headLines {
			if headLines[i] != bufferLines[i] {
				same = false
				break
			}
		}
		if same {
			for i := range mapping {
				mapping[i] = i
			}
			return mapping
		}
	}
	diffLines := linediff.Lines(strings.Join(headLines, "\n")+"\n", strings.Join(bufferLines, "\n")+"\n")
	for _, dl := range diffLines {
		if dl.Kind == linediff.Same && dl.Old >= 1 && dl.New >= 1 {
			if dl.New-1 < len(mapping) && dl.Old-1 < len(headLines) {
				mapping[dl.New-1] = dl.Old - 1
			}
		}
	}
	return mapping
}

// BlameFile computes inline Git blame for filePath, attributing unchanged lines to their
// HEAD commits and marking working-tree edits as uncommitted.
func BlameFile(ctx context.Context, filePath string) BlameResult {
	bufBytes, err := readDiskFileLimited(filePath, maxBlameFileBytes)
	if err != nil {
		if err == errOutputTooLarge {
			return BlameResult{Kind: BlameTooLarge}
		}
		return BlameResult{Kind: BlameUnavailable}
	}
	return BlameBuffer(ctx, filePath, bufBytes)
}

// BlameBuffer maps the exact preview snapshot to its last committed contents.
func BlameBuffer(ctx context.Context, filePath string, bufBytes []byte) BlameResult {
	if bytes.IndexByte(bufBytes, 0) >= 0 {
		return BlameResult{Kind: BlameUnavailable}
	}
	if len(bufBytes) > maxBlameFileBytes || bytes.Count(bufBytes, []byte{'\n'}) >= maxBlameLines {
		return BlameResult{Kind: BlameTooLarge}
	}
	clean := filepath.Clean(filePath)
	fileDir := filepath.Dir(clean)
	fileName := filepath.Base(clean)

	head, ok := resolveBlameHead(ctx, fileDir)
	if !ok {
		return BlameResult{Kind: BlameUnavailable}
	}
	baseline := head.oid
	if head.shallow {
		baseline += "+shallow"
	}
	repoPath := head.prefix + fileName
	cacheKey := head.commonDir + "\x00" + baseline + "\x00" + repoPath

	cached, hit := headBlameCache.get(cacheKey)
	if !hit {
		cached = loadHeadBlame(ctx, fileDir, fileName, repoPath, head.oid, baseline)
		if cached.kind != BlameUnavailable {
			headBlameCache.set(cacheKey, cached)
		}
	}
	if cached.kind != BlameReady {
		return BlameResult{Kind: cached.kind, HeadOID: head.oid}
	}

	bufLines := SplitBlameLines(string(bufBytes))
	mapping := MapBufferLinesToHead(cached.headLines, bufLines)

	lines := make([]BlameLine, len(bufLines))
	for i, headIdx := range mapping {
		if headIdx < 0 || headIdx >= len(cached.lineCommit) || cached.lineCommit[headIdx] < 0 {
			lines[i] = BlameLine{Line: i + 1, Uncommitted: true, CommitIndex: -1}
		} else {
			lines[i] = BlameLine{Line: i + 1, CommitIndex: cached.lineCommit[headIdx]}
		}
	}
	commits := append([]BlameCommit(nil), cached.commits...)
	return BlameResult{
		Kind:    BlameReady,
		HeadOID: head.oid,
		Commits: commits,
		Lines:   lines,
	}
}

func loadHeadBlame(ctx context.Context, fileDir, fileName, repoPath, oid, baseline string) *cachedHeadBlame {
	var (
		blobBytes []byte
		blobErr   error
		blameOut  string
		blameBig  bool
		blameErr  error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		blobBytes, _, blobErr = runGit(ctx, fileDir, []string{"cat-file", "blob", oid + ":" + repoPath}, runOpts{maxBytes: maxBlameFileBytes})
	}()
	go func() {
		defer wg.Done()
		blameOut, blameBig, blameErr = runBlameIncremental(ctx, fileDir, fileName, oid, false)
	}()
	wg.Wait()

	if blobErr == errOutputTooLarge || blameBig || bytes.Count(blobBytes, []byte{'\n'}) >= maxBlameLines {
		return &cachedHeadBlame{kind: BlameTooLarge, headOID: baseline}
	}
	if blobErr != nil {
		if ge, ok := blobErr.(*gitError); ok {
			msg := strings.ToLower(ge.stderr)
			if strings.Contains(msg, "does not exist") || strings.Contains(msg, "not a valid object") || strings.Contains(msg, "path") {
				return &cachedHeadBlame{kind: BlameUntracked, headOID: baseline}
			}
		}
		return &cachedHeadBlame{kind: BlameUnavailable, headOID: baseline}
	}
	if bytes.IndexByte(blobBytes, 0) >= 0 || blameErr != nil {
		return &cachedHeadBlame{kind: BlameUnavailable, headOID: baseline}
	}
	commits, lineCommit := ParseBlameIncremental(blameOut)
	return &cachedHeadBlame{
		kind:       BlameReady,
		headOID:    baseline,
		headLines:  SplitBlameLines(string(blobBytes)),
		commits:    commits,
		lineCommit: lineCommit,
	}
}

func readDiskFileLimited(path string, maxBytes int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, overflow, err := readLimited(f, maxBytes)
	if err != nil {
		return nil, err
	}
	if overflow {
		return nil, errOutputTooLarge
	}
	return b, nil
}
