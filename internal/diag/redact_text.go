package diag

import (
	"net/netip"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// PublicOptions says what RedactPublic knows to be private.
type PublicOptions struct {
	Secrets [][]byte // values of the credential store
	Home    string
	// Projects are folders whose names are the user's business.
	Projects []string
	// Names are names of this computer and its user.
	Names []string
}

// What RedactPublic puts in place of what it takes out.
const (
	RedactedPath    = "<路径>"
	RedactedProject = "<项目>"
	RedactedURL     = "<网址>"
	RedactedEmail   = "<邮箱>"
	RedactedIP      = "<IP>"
	RedactedName    = "<名字>"
	RedactedID      = "<编号>"
	RedactedText    = "<内容>"
)

var (
	// Error texts of Go name a file bare, spaces and all, up to ": ".
	publicOpPath = regexp.MustCompile(`\b(open|stat|lstat|readlink|read|write|mkdir|remove|rename|unlinkat|chdir|chmod|exec|fork/exec|scandir) (?:~?/|[A-Za-z]:[\\/]|\\\\)[^\n]*?(: |$)`)
	// Quoted: a path, or anything in a language the log's own words use.
	publicQuoted = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"|「[^」\n]*」|“[^”\n]*”`)
	publicURL    = regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	// Build paths in a Go traceback keep the file's name: that is where the
	// crash is, and the names are this program's own sources.
	publicGoFile = regexp.MustCompile(`(^|[\s"'=(\[,:])(?:~?/|[A-Za-z]:[\\/])[^\n"'<>]*?([^\s/\\"'<>]+\.(?:go|s):\d+)`)
	publicPath   = regexp.MustCompile(`(^|[\s"'=(\[,:;<>|@])(?:~[\\/]|/[^\s/"'<>:;,)\]|]+/|[A-Za-z]:[\\/]|\\\\)[^\s"'<>:;,)\]|]*`)
	publicEmail  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\w`)
	publicIPv4   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	publicIPv6   = regexp.MustCompile(`[0-9A-Fa-f:]*:[0-9A-Fa-f]*:[0-9A-Fa-f:.]*`)
	publicID     = regexp.MustCompile(`[A-Za-z0-9+/_=-]{24,}`)
)

// RedactPublic is the redaction for text that is to be shown to everyone,
// such as a GitHub issue. On top of the diagnostics bundle's (secrets by
// value and by shape) it takes out paths, project folders, addresses,
// names and quoted words, and counts what it took. The user still reads
// the result before it goes anywhere: patterns do not know everything.
func RedactPublic(s string, o PublicOptions) (string, int) {
	r := newRedactor(o.Secrets, "")
	s = string(r.redact([]byte(strings.ToValidUTF8(s, ""))))
	n := r.count
	sub := func(re *regexp.Regexp, fn func(m []string) string) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			out := fn(re.FindStringSubmatch(m))
			if out != m {
				n++
			}
			return out
		})
	}

	// Known folders first: their names may hold spaces no pattern follows.
	dirs := append([]string(nil), o.Projects...)
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range append(dirs, o.Home) {
		d = strings.TrimRight(d, `/\`)
		if len(d) < 2 || d == filepath.VolumeName(d) {
			continue
		}
		label := RedactedProject
		if d == strings.TrimRight(o.Home, `/\`) {
			label = "~"
		}
		for _, form := range []string{strings.ReplaceAll(d, `\`, `\\`), d, filepath.ToSlash(d)} {
			re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(form) + `([^\w.-]|$)`)
			sub(re, func(m []string) string { return label + m[1] })
		}
	}
	sub(publicURL, func(m []string) string { return RedactedURL })
	s = eachLine(s, func(line string) string {
		return publicOpPath.ReplaceAllStringFunc(line, func(m string) string {
			p := publicOpPath.FindStringSubmatch(m)
			n++
			return p[1] + " " + RedactedPath + p[2]
		})
	})
	s = eachLine(s, func(line string) string {
		return publicGoFile.ReplaceAllStringFunc(line, func(m string) string {
			p := publicGoFile.FindStringSubmatch(m)
			n++
			return p[1] + "…" + p[2]
		})
	})
	sub(publicQuoted, func(m []string) string {
		open, inner, end := quoteParts(m[0])
		if inner == "" || inner == Redacted || plainWord(inner) {
			return m[0]
		}
		return open + RedactedText + end
	})
	sub(publicPath, func(m []string) string { return m[1] + RedactedPath })
	// What follows a project's label is a file of the project.
	sub(regexp.MustCompile(RedactedProject+`[\\/][^\s"':;,)\]]*`), func([]string) string { return RedactedProject })
	sub(publicEmail, func([]string) string { return RedactedEmail })
	sub(publicIPv4, func([]string) string { return RedactedIP })
	sub(publicIPv6, func(m []string) string {
		if _, err := netip.ParseAddr(strings.TrimRight(m[0], ":.")); err != nil {
			return m[0]
		}
		return RedactedIP
	})
	sub(publicID, func(m []string) string {
		if !strings.ContainsAny(m[0], "0123456789") || !strings.ContainsFunc(m[0], letter) {
			return m[0] // a long word, or a rule of dashes
		}
		return RedactedID
	})
	for _, name := range o.Names {
		if name = strings.TrimSpace(name); len([]rune(name)) < 2 {
			continue
		}
		re := regexp.MustCompile(`(?i)(^|[^\w])` + regexp.QuoteMeta(name) + `([^\w]|$)`)
		sub(re, func(m []string) string { return m[1] + RedactedName + m[2] })
	}
	return s, n
}

func letter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

func eachLine(s string, fn func(string) string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = fn(l)
	}
	return strings.Join(lines, "\n")
}

func quoteParts(q string) (open, inner, end string) {
	r := []rune(q)
	return string(r[0]), string(r[1 : len(r)-1]), string(r[len(r)-1])
}

// plainWord reports whether a quoted text is one identifier (a method, a
// flag), which says nothing of the user.
func plainWord(s string) bool {
	if len(s) > 24 {
		return false
	}
	for _, r := range s {
		if !letter(r) && !(r >= '0' && r <= '9') && !strings.ContainsRune("._-", r) {
			return false
		}
	}
	return true
}
