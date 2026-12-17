// Package fileops implements workspace file search and replace, Quick Open
// fuzzy file and symbol matching, file tree operations with undoable trash,
// Git status inspection, directory watching, and external editor launching.
package fileops

import (
	"path"
	"strings"
)

// SplitGlobs splits a comma-separated glob string while respecting commas
// inside brace expansions ({a,b}), character classes ([a,b]), and backslash
// escapes (\,).
func SplitGlobs(raw string) []string {
	var out []string
	var cur strings.Builder
	braceDepth := 0
	inClass := false
	escaped := false

	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s != "" {
			out = append(out, s)
		}
	}

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			cur.WriteRune(r)
			escaped = true
			continue
		}
		if inClass {
			if r == ']' {
				inClass = false
			}
			cur.WriteRune(r)
			continue
		}
		switch r {
		case '[':
			inClass = true
			cur.WriteRune(r)
		case '{':
			braceDepth++
			cur.WriteRune(r)
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			cur.WriteRune(r)
		case ',':
			if braceDepth == 0 {
				flush()
			} else {
				cur.WriteRune(r)
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// NormalizeGlob normalizes a user-supplied glob pattern for root-relative
// matching: converts backslashes to slashes and rewrites leading "./" to "/".
func NormalizeGlob(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = "/" + strings.TrimPrefix(p, "./")
	}
	return p
}

// EscapeRGGlob escapes glob metacharacters so a literal directory path can be
// passed to ripgrep --glob.
func EscapeRGGlob(relPath string) string {
	relPath = strings.ReplaceAll(relPath, "\\", "/")
	var b strings.Builder
	for i, r := range relPath {
		if i == 0 && (r == '#' || r == '!') {
			b.WriteByte('\\')
		}
		switch r {
		case '*', '?', '[', ']', '{', '}':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// RGIncludeGlobs converts a comma-separated include pattern into ripgrep --glob
// values matching Orca's rules (anchoring "./" to "/", expanding bare names
// to match both files and subdirectories).
func RGIncludeGlobs(raw string) []string {
	parts := SplitGlobs(raw)
	if len(parts) == 0 {
		return nil
	}
	var out []string
	for _, rawPat := range parts {
		p := NormalizeGlob(rawPat)
		if p == "" {
			continue
		}
		if p == "/" {
			continue
		}
		// Escape leading '#' so ripgrep does not treat it as a comment.
		esc := func(s string) string {
			if strings.HasPrefix(s, "#") {
				return "\\" + s
			}
			return s
		}
		if strings.HasSuffix(p, "/") {
			trimmed := strings.TrimRight(p, "/")
			if trimmed == "" {
				continue
			}
			out = append(out, esc(trimmed+"/**"))
			continue
		}
		if !strings.Contains(p, "/") {
			out = append(out, esc("**/"+p), esc("**/"+p+"/**"))
		} else {
			out = append(out, esc(p), esc(p+"/**"))
		}
	}
	if len(out) == 0 {
		// Non-empty include that expanded to nothing must match nothing.
		return []string{"!*"}
	}
	return out
}

// RGExcludeGlobs converts a comma-separated exclude pattern into negated
// ripgrep --glob values.
func RGExcludeGlobs(raw string) []string {
	parts := SplitGlobs(raw)
	if len(parts) == 0 {
		return nil
	}
	var out []string
	for _, rawPat := range parts {
		p := NormalizeGlob(rawPat)
		if p == "" || p == "/" {
			continue
		}
		p = strings.TrimPrefix(p, "!")
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "/") {
			out = append(out, "!"+strings.TrimRight(p, "/")+"/**")
			continue
		}
		if !strings.Contains(p, "/") {
			out = append(out, "!**/"+p, "!**/"+p+"/**")
		} else {
			out = append(out, "!"+p, "!"+p+"/**")
		}
	}
	return out
}

// MatchGlobs reports whether a slash-separated root-relative path matches at
// least one pattern in the comma-separated list.
func MatchGlobs(raw, relSlash string) bool {
	parts := SplitGlobs(raw)
	if len(parts) == 0 {
		return false
	}
	relSlash = strings.TrimPrefix(strings.ReplaceAll(relSlash, "\\", "/"), "/")
	for _, rawPat := range parts {
		if matchSingleGlob(rawPat, relSlash) {
			return true
		}
	}
	return false
}

func matchSingleGlob(rawPat, relSlash string) bool {
	p := NormalizeGlob(rawPat)
	if p == "" || p == "/" {
		return false
	}
	anchored := strings.HasPrefix(p, "/")
	if anchored {
		p = strings.TrimPrefix(p, "/")
	}
	dirOnly := strings.HasSuffix(p, "/")
	if dirOnly {
		p = strings.TrimRight(p, "/")
	}
	if p == "" {
		return false
	}

	expanded := expandBraces(p)
	for _, pat := range expanded {
		if matchExpandedGlob(pat, relSlash, anchored, dirOnly) {
			return true
		}
	}
	return false
}

func matchExpandedGlob(pat, relSlash string, anchored, dirOnly bool) bool {
	if dirOnly {
		if anchored {
			return matchDoublestar(pat+"/**", relSlash)
		}
		if strings.Contains(pat, "/") {
			return matchDoublestar(pat+"/**", relSlash) || matchDoublestar("**/"+pat+"/**", relSlash)
		}
		return matchDoublestar("**/"+pat+"/**", relSlash)
	}
	if anchored {
		return matchDoublestar(pat, relSlash) || matchDoublestar(pat+"/**", relSlash)
	}
	if !strings.Contains(pat, "/") {
		// Bare pattern like "*.go" or "vendor" matches basename or any path segment / dir.
		base := path.Base(relSlash)
		if matchSegment(pat, base) {
			return true
		}
		return matchDoublestar("**/"+pat+"/**", relSlash)
	}
	return matchDoublestar(pat, relSlash) ||
		matchDoublestar(pat+"/**", relSlash) ||
		matchDoublestar("**/"+pat, relSlash) ||
		matchDoublestar("**/"+pat+"/**", relSlash)
}

// expandBraces expands top-level and nested {a,b} alternatives (capped to avoid
// exponential blowup on malicious patterns).
func expandBraces(p string) []string {
	const maxExpanded = 64
	start := -1
	depth := 0
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' && i+1 < len(p) {
			i++
			continue
		}
		if p[i] == '{' {
			if depth == 0 {
				start = i
			}
			depth++
		} else if p[i] == '}' {
			depth--
			if depth == 0 && start >= 0 {
				prefix := p[:start]
				suffix := p[i+1:]
				body := p[start+1 : i]
				alts := splitTopLevelCommas(body)
				if len(alts) <= 1 {
					return []string{p}
				}
				var out []string
				for _, alt := range alts {
					for _, sub := range expandBraces(prefix + alt + suffix) {
						out = append(out, sub)
						if len(out) >= maxExpanded {
							return out
						}
					}
				}
				return out
			}
		}
	}
	return []string{p}
}

func splitTopLevelCommas(s string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			cur.WriteByte(s[i])
			cur.WriteByte(s[i+1])
			i++
			continue
		}
		switch s[i] {
		case '{':
			depth++
			cur.WriteByte(s[i])
		case '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(s[i])
		case ',':
			if depth == 0 {
				out = append(out, cur.String())
				cur.Reset()
			} else {
				cur.WriteByte(s[i])
			}
		default:
			cur.WriteByte(s[i])
		}
	}
	out = append(out, cur.String())
	return out
}

// matchDoublestar matches slash-separated pattern segments supporting "**".
func matchDoublestar(pat, target string) bool {
	pSegs := strings.Split(pat, "/")
	tSegs := strings.Split(target, "/")
	return matchSegs(pSegs, tSegs)
}

func matchSegs(p, t []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			// Collapse consecutive "**".
			for len(p) > 1 && p[1] == "**" {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(t); i++ {
				if matchSegs(p[1:], t[i:]) {
					return true
				}
			}
			return false
		}
		if len(t) == 0 {
			return false
		}
		if !matchSegment(p[0], t[0]) {
			return false
		}
		p = p[1:]
		t = t[1:]
	}
	return len(t) == 0
}

func matchSegment(pat, name string) bool {
	ok, err := path.Match(pat, name)
	if err != nil {
		return pat == name
	}
	return ok
}
