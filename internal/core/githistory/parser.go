package githistory

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	decorationSep       = "\x1f"
	legacyDecorationSep = ", "
	// Git <2.43 echoes %(decorate:...) verbatim with exit 0; keep %D as fallback.
	logCommitFormat               = "%H%n%aN%n%aE%n%at%n%ct%n%P%n%(decorate:prefix=,suffix=,separator=%x1f)%n%D%n%B"
	unexpandedDecoratePlaceholder = "%(decorate:prefix=,suffix=,separator=" + decorationSep + ")"
)

func commitSubject(message string) string {
	line := message
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if line == "" {
		return "(无提交说明)"
	}
	return line
}

func isRemoteHeadDecoration(ref string) bool {
	if !strings.HasPrefix(ref, "refs/remotes/") {
		return false
	}
	rest := strings.TrimPrefix(ref, "refs/remotes/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return false
	}
	tail := rest[slash+1:]
	return tail == "HEAD" || strings.HasPrefix(tail, "HEAD ") || strings.HasPrefix(tail, "HEAD\t")
}

func parseDecorationRefs(raw, revision, sep string) []Ref {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, sep)
	var refs []Ref
	for _, part := range parts {
		ref := strings.TrimSpace(part)
		if ref == "" || ref == "HEAD" || isRemoteHeadDecoration(ref) {
			continue
		}
		switch {
		case strings.HasPrefix(ref, "HEAD -> refs/heads/"):
			id := strings.TrimPrefix(ref, "HEAD -> ")
			refs = append(refs, Ref{
				ID:       id,
				Name:     strings.TrimPrefix(id, "refs/heads/"),
				Revision: revision,
				Category: RefBranch,
				Color:    ColorNone,
			})
		case strings.HasPrefix(ref, "refs/heads/"):
			refs = append(refs, Ref{
				ID:       ref,
				Name:     strings.TrimPrefix(ref, "refs/heads/"),
				Revision: revision,
				Category: RefBranch,
				Color:    ColorNone,
			})
		case strings.HasPrefix(ref, "refs/remotes/"):
			refs = append(refs, Ref{
				ID:       ref,
				Name:     strings.TrimPrefix(ref, "refs/remotes/"),
				Revision: revision,
				Category: RefRemoteBranch,
				Color:    ColorNone,
			})
		case strings.HasPrefix(ref, "tag: refs/tags/"):
			id := strings.TrimPrefix(ref, "tag: ")
			refs = append(refs, Ref{
				ID:       id,
				Name:     strings.TrimPrefix(id, "refs/tags/"),
				Revision: revision,
				Category: RefTag,
				Color:    ColorNone,
			})
		}
	}
	sortRefsByCategory(refs)
	return refs
}

func refCategoryRank(id string) int {
	switch {
	case strings.HasPrefix(id, "refs/heads/"):
		return 1
	case strings.HasPrefix(id, "refs/remotes/"):
		return 2
	case strings.HasPrefix(id, "refs/tags/"):
		return 3
	default:
		return 99
	}
}

func sortRefsByCategory(refs []Ref) {
	sort.SliceStable(refs, func(i, j int) bool {
		ri, rj := refCategoryRank(refs[i].ID), refCategoryRank(refs[j].ID)
		if ri != rj {
			return ri < rj
		}
		return refs[i].Name < refs[j].Name
	})
}

func refFromFullName(fullName, fallbackName, revision string) Ref {
	id := fullName
	if id == "" {
		id = fallbackName
	}
	switch {
	case strings.HasPrefix(id, "refs/heads/"):
		return Ref{
			ID:       id,
			Name:     strings.TrimPrefix(id, "refs/heads/"),
			Revision: revision,
			Category: RefBranch,
			Color:    ColorNone,
		}
	case strings.HasPrefix(id, "refs/remotes/"):
		return Ref{
			ID:       id,
			Name:     strings.TrimPrefix(id, "refs/remotes/"),
			Revision: revision,
			Category: RefRemoteBranch,
			Color:    ColorNone,
		}
	case strings.HasPrefix(id, "refs/tags/"):
		return Ref{
			ID:       id,
			Name:     strings.TrimPrefix(id, "refs/tags/"),
			Revision: revision,
			Category: RefTag,
			Color:    ColorNone,
		}
	default:
		name := fallbackName
		if name == "" {
			name = ShortHash(revision)
		}
		return Ref{
			ID:       id,
			Name:     name,
			Revision: revision,
			Category: RefCommit,
			Color:    ColorNone,
		}
	}
}

// parseLogOutput parses NUL-delimited `git log --format=<logCommitFormat> -z` output.
func parseLogOutput(stdout string) []Commit {
	if stdout == "" {
		return nil
	}
	records := strings.Split(stdout, "\x00")
	items := make([]Commit, 0, len(records))
	for _, raw := range records {
		rec := strings.TrimLeft(raw, "\n")
		if strings.TrimSpace(rec) == "" {
			continue
		}
		var fields [8]string
		pos := 0
		for i := 0; i < 8; i++ {
			nl := strings.IndexByte(rec[pos:], '\n')
			if nl < 0 {
				fields[i] = strings.TrimSuffix(rec[pos:], "\r")
				pos = len(rec)
				break
			}
			fields[i] = strings.TrimSuffix(rec[pos:pos+nl], "\r")
			pos += nl + 1
		}
		hash := strings.TrimSpace(fields[0])
		if !IsFullOID(hash) {
			continue
		}
		authorName := fields[1]
		authorEmail := fields[2]
		var ts time.Time
		if secs, err := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64); err == nil {
			ts = time.Unix(secs, 0)
		}
		var parents []string
		if p := strings.TrimSpace(fields[5]); p != "" {
			parents = strings.Fields(p)
		}
		decorateField := fields[6]
		sep := decorationSep
		decorations := decorateField
		if decorateField == unexpandedDecoratePlaceholder {
			sep = legacyDecorationSep
			decorations = fields[7]
		}
		message := strings.TrimSuffix(rec[pos:], "\n")
		message = strings.TrimSuffix(message, "\r")
		items = append(items, Commit{
			ID:          hash,
			ShortID:     ShortHash(hash),
			ParentIDs:   parents,
			Subject:     commitSubject(message),
			Message:     message,
			Author:      authorName,
			AuthorEmail: authorEmail,
			Timestamp:   ts,
			References:  parseDecorationRefs(decorations, hash, sep),
		})
	}
	return items
}
