package githistory

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var validFullRefPattern = regexp.MustCompile(`^refs/(heads|remotes|tags)/[^\s~^:?*\[\\]+$`)

// IsValidRefName reports whether name is a full branch/remote/tag ref safe to pass to git.
func IsValidRefName(name string) bool {
	if !validFullRefPattern.MatchString(name) {
		return false
	}
	for _, r := range name {
		if r <= 32 || r == 127 {
			return false
		}
	}
	return true
}

func validateRefsFilter(filter FilterMode, refs []string) error {
	if filter != FilterRefs {
		return nil
	}
	if len(refs) > 1000 {
		return errors.New("筛选的引用数量超过上限")
	}
	for _, r := range refs {
		if !IsValidRefName(r) {
			return fmt.Errorf("无效的引用名：%s", r)
		}
	}
	return nil
}

type pinnedHistory struct {
	dir          string
	filterKey    string
	revisions    []string
	resolvedRefs []string
	expiresAt    time.Time
}

type tokenStore struct {
	mu      sync.Mutex
	entries map[string]pinnedHistory
}

var historyTokens = &tokenStore{entries: map[string]pinnedHistory{}}

const (
	tokenTTL  = 15 * time.Minute
	maxTokens = 64
)

func filterIdentity(filter FilterMode, refs []string) string {
	if filter != FilterRefs {
		return string(filter)
	}
	sorted := append([]string(nil), refs...)
	sort.Strings(sorted)
	return "refs:" + strings.Join(sorted, "\x00")
}

func (ts *tokenStore) put(dir string, filter FilterMode, refs, revisions, resolved []string) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])

	ts.mu.Lock()
	defer ts.mu.Unlock()
	now := time.Now()
	for k, v := range ts.entries {
		if now.After(v.expiresAt) {
			delete(ts.entries, k)
		}
	}
	if len(ts.entries) >= maxTokens {
		// Evict the soonest-expiring entry.
		var oldestKey string
		var oldestTime time.Time
		for k, v := range ts.entries {
			if oldestKey == "" || v.expiresAt.Before(oldestTime) {
				oldestKey, oldestTime = k, v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(ts.entries, oldestKey)
		}
	}
	ts.entries[token] = pinnedHistory{
		dir:          dir,
		filterKey:    filterIdentity(filter, refs),
		revisions:    append([]string(nil), revisions...),
		resolvedRefs: append([]string(nil), resolved...),
		expiresAt:    now.Add(tokenTTL),
	}
	return token
}

func (ts *tokenStore) get(token, dir string, filter FilterMode, refs []string) (pinnedHistory, bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	entry, ok := ts.entries[token]
	if !ok {
		return pinnedHistory{}, false
	}
	if time.Now().After(entry.expiresAt) {
		delete(ts.entries, token)
		return pinnedHistory{}, false
	}
	if entry.dir != dir || entry.filterKey != filterIdentity(filter, refs) {
		return pinnedHistory{}, false
	}
	entry.expiresAt = time.Now().Add(tokenTTL)
	ts.entries[token] = entry
	return entry, true
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

func resolveCommitOID(ctx context.Context, dir, ref string) string {
	if !IsSafeRef(ref) {
		return ""
	}
	out, _, err := runGit(ctx, dir, []string{"rev-parse", "--verify", "--end-of-options", ref + "^{commit}"}, runOpts{})
	if err != nil {
		return ""
	}
	oid := strings.TrimSpace(string(out))
	if !IsFullOID(oid) {
		return ""
	}
	return oid
}

func currentBranchName(ctx context.Context, dir string) string {
	out, _, err := runGit(ctx, dir, []string{"symbolic-ref", "--quiet", "HEAD"}, runOpts{})
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
}

func resolveCurrentRef(ctx context.Context, dir, headOID string) (*Ref, string) {
	branch := currentBranchName(ctx, dir)
	if branch != "" {
		return &Ref{
			ID:       "refs/heads/" + branch,
			Name:     branch,
			Revision: headOID,
			Category: RefBranch,
			Color:    ColorHead,
		}, branch
	}
	return &Ref{
		ID:       headOID,
		Name:     ShortHash(headOID),
		Revision: headOID,
		Category: RefCommit,
		Color:    ColorHead,
	}, ""
}

func resolveUpstreamRef(ctx context.Context, dir, branch string) *Ref {
	if branch == "" {
		return nil
	}
	out, _, err := runGit(ctx, dir, []string{"for-each-ref", "--format=%(upstream)%00%(upstream:short)", "refs/heads/" + branch}, runOpts{})
	if err != nil {
		return nil
	}
	parts := strings.Split(strings.TrimRight(string(out), "\r\n"), "\x00")
	if len(parts) < 2 {
		return nil
	}
	fullName := strings.TrimSpace(parts[0])
	shortName := strings.TrimSpace(parts[1])
	if fullName == "" || shortName == "" {
		return nil
	}
	oid := resolveCommitOID(ctx, dir, fullName)
	if oid == "" {
		return nil
	}
	ref := refFromFullName(fullName, shortName, oid)
	ref.Color = ColorRemote
	return &ref
}

// ListRefs lists local branches, remote branches, and tags in the repository, optionally filtered by query.
func ListRefs(ctx context.Context, dir, query string) ([]Ref, error) {
	out, _, err := runGit(ctx, dir, []string{
		"for-each-ref",
		"--format=%(objectname)%00%(objecttype)%00%(*objectname)%00%(*objecttype)%00%(symref)%00%(refname)%00%(worktreepath)%00",
		"refs/heads",
		"refs/remotes",
		"refs/tags",
	}, runOpts{})
	if err != nil {
		return nil, err
	}
	search := strings.ToLower(strings.TrimSpace(query))
	type rawRow struct {
		oid, objType, peeledOID, peeledType, symref, name, worktreePath string
	}
	var rows []rawRow
	var nested []rawRow
	for _, line := range strings.Split(string(out), "\x00\n") {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\x00")
		if len(cols) < 6 {
			continue
		}
		wt := ""
		if len(cols) >= 7 {
			wt = cols[6]
		}
		r := rawRow{
			oid:          cols[0],
			objType:      cols[1],
			peeledOID:    cols[2],
			peeledType:   cols[3],
			symref:       cols[4],
			name:         cols[5],
			worktreePath: wt,
		}
		if r.name == "" || r.symref != "" {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(r.name), search) {
			continue
		}
		rows = append(rows, r)
		if r.peeledType == "tag" {
			nested = append(nested, r)
		}
	}

	peeled := map[string]string{}
	if len(nested) > 0 {
		var sb strings.Builder
		for _, r := range nested {
			sb.WriteString(r.oid)
			sb.WriteString("^{commit}\n")
		}
		if pOut, _, pErr := runGit(ctx, dir, []string{"cat-file", "--batch-check=%(objectname) %(objecttype)"}, runOpts{stdin: sb.String()}); pErr == nil {
			lines := strings.Split(strings.TrimRight(string(pOut), "\r\n"), "\n")
			for i, l := range lines {
				if i >= len(nested) {
					break
				}
				fields := strings.Fields(l)
				if len(fields) >= 2 && fields[1] == "commit" && IsFullOID(fields[0]) {
					peeled[nested[i].name] = fields[0]
				}
			}
		}
	}

	refs := make([]Ref, 0, len(rows))
	for _, r := range rows {
		var rev string
		switch {
		case r.objType == "commit":
			rev = r.oid
		case r.peeledType == "commit":
			rev = r.peeledOID
		default:
			rev = peeled[r.name]
		}
		if !IsFullOID(rev) {
			continue
		}
		ref := refFromFullName(r.name, r.name, rev)
		ref.WorktreePath = r.worktreePath
		refs = append(refs, ref)
	}
	sortRefsByCategory(refs)
	return refs, nil
}

func matchesQuery(c Commit, lowerQuery string) bool {
	if strings.Contains(strings.ToLower(c.ID), lowerQuery) ||
		strings.Contains(strings.ToLower(c.Message), lowerQuery) ||
		strings.Contains(strings.ToLower(c.Author), lowerQuery) ||
		strings.Contains(strings.ToLower(c.AuthorEmail), lowerQuery) {
		return true
	}
	for _, r := range c.References {
		if strings.Contains(strings.ToLower(r.Name), lowerQuery) {
			return true
		}
	}
	return false
}

// LoadHistory loads one paginated slice of Git commits in topological order.
func LoadHistory(ctx context.Context, dir string, opts HistoryOptions) (*HistoryResult, error) {
	filter := opts.Filter
	if filter == "" {
		filter = FilterAll
	}
	if err := validateRefsFilter(filter, opts.Refs); err != nil {
		return nil, err
	}
	limit := clampLimit(opts.Limit)
	skip := opts.Skip
	if skip < 0 {
		skip = 0
	}

	empty := &HistoryResult{
		Limit:  limit,
		Skip:   skip,
		Filter: filter,
	}

	var pinned *pinnedHistory
	if opts.HistoryToken != "" {
		if p, ok := historyTokens.get(opts.HistoryToken, dir, filter, opts.Refs); ok {
			pinned = &p
		} else {
			empty.HistoryChanged = true
			return empty, nil
		}
	}

	headOID := resolveCommitOID(ctx, dir, "HEAD")
	var currentRef *Ref
	var branchName string
	if headOID != "" {
		currentRef, branchName = resolveCurrentRef(ctx, dir, headOID)
	}
	remoteRef := resolveUpstreamRef(ctx, dir, branchName)

	var revisions []string
	var resolvedRefs []string
	if pinned != nil {
		revisions = pinned.revisions
		resolvedRefs = pinned.resolvedRefs
	} else if filter == FilterHead {
		if headOID != "" {
			revisions = []string{headOID}
		}
	} else {
		catalog, err := ListRefs(ctx, dir, "")
		if err != nil {
			return nil, err
		}
		seenRev := map[string]bool{}
		addRev := func(oid string) {
			if oid != "" && !seenRev[oid] {
				seenRev[oid] = true
				revisions = append(revisions, oid)
			}
		}
		if filter == FilterAll && headOID != "" {
			addRev(headOID)
		}
		if filter == FilterRefs {
			wanted := make(map[string]bool, len(opts.Refs))
			for _, id := range opts.Refs {
				wanted[id] = true
			}
			for _, r := range catalog {
				if wanted[r.ID] {
					resolvedRefs = append(resolvedRefs, r.ID)
					addRev(r.Revision)
				}
			}
			sort.Strings(resolvedRefs)
		} else {
			for _, r := range catalog {
				addRev(r.Revision)
			}
		}
	}

	token := opts.HistoryToken
	if token == "" {
		token = historyTokens.put(dir, filter, opts.Refs, revisions, resolvedRefs)
	}

	res := &HistoryResult{
		CurrentRef:   currentRef,
		RemoteRef:    remoteRef,
		Limit:        limit,
		Skip:         skip,
		Filter:       filter,
		ResolvedRefs: resolvedRefs,
		HistoryToken: token,
	}
	if len(revisions) == 0 {
		return res, nil
	}

	query := strings.TrimSpace(opts.Query)
	if query != "" {
		return loadFilteredHistory(ctx, dir, revisions, query, skip, limit, pinned != nil, res)
	}

	args := []string{
		"log",
		"--no-show-signature",
		"--no-color",
		"--encoding=UTF-8",
		"--format=" + logCommitFormat,
		"-z",
		"--topo-order",
		"--decorate=full",
	}
	if skip > 0 {
		args = append(args, "--skip="+strconv.Itoa(skip))
	}
	args = append(args, "-n"+strconv.Itoa(limit+1))
	var stdin string
	if filter == FilterHead && pinned == nil {
		args = append(args, revisions...)
	} else {
		args = append(args, "--stdin")
		stdin = strings.Join(revisions, "\n") + "\n"
	}

	out, _, err := runGit(ctx, dir, args, runOpts{stdin: stdin})
	if err != nil {
		if pinned != nil && isChangedHistoryError(err) {
			res.HistoryChanged = true
			return res, nil
		}
		return nil, err
	}
	parsed := parseLogOutput(string(out))
	if len(parsed) > limit {
		res.HasMore = true
		parsed = parsed[:limit]
	}
	res.Items = parsed
	return res, nil
}

func loadFilteredHistory(
	ctx context.Context,
	dir string,
	revisions []string,
	query string,
	skip, limit int,
	isPinned bool,
	res *HistoryResult,
) (*HistoryResult, error) {
	lower := strings.ToLower(query)
	// Read one NUL-terminated record at a time. A rare match may be
	// anywhere in the selected history, and a revision-like search string
	// must never escape the selected branches.
	args := []string{"log", "--no-show-signature", "--no-color", "--encoding=UTF-8",
		"--format=" + logCommitFormat, "-z", "--topo-order", "--decorate=full", "--stdin"}
	cmd := gitCommand(ctx, dir, args, runOpts{stdin: strings.Join(revisions, "\n") + "\n"})
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 1 << 20}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	scan := bufio.NewScanner(pipe)
	scan.Buffer(make([]byte, 64<<10), 32<<20)
	scan.Split(func(data []byte, eof bool) (int, []byte, error) {
		if n := bytes.IndexByte(data, 0); n >= 0 {
			return n + 1, data[:n], nil
		}
		if eof && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for scan.Scan() {
		records := parseLogOutput(scan.Text())
		if len(records) == 0 || !matchesQuery(records[0], lower) {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		if len(res.Items) == limit {
			res.HasMore = true
			break
		}
		res.Items = append(res.Items, records[0])
	}
	if res.HasMore || scan.Err() != nil {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if scan.Err() != nil {
		return nil, scan.Err()
	}
	if err != nil && !res.HasMore {
		failure := &gitError{args: args, stderr: stderr.String(), err: err}
		if isPinned && isChangedHistoryError(failure) {
			res.HistoryChanged = true
			return res, nil
		}
		return nil, failure
	}
	return res, nil
}

func isChangedHistoryError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "bad object") ||
		strings.Contains(msg, "unknown revision") ||
		strings.Contains(msg, "invalid object") ||
		strings.Contains(msg, "bad revision")
}
