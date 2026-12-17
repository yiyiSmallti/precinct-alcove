package app

import (
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/diag"
)

// DefaultIssueRepo is the GitHub repository crash reports and feedback go to.
const DefaultIssueRepo = "yiyiSmallti/precinct-alcove"

// issueURLMax is how long an issue's link may be. GitHub answers a longer
// one than about 8 KB with an error, and Windows hands a program no link
// past 2083 characters.
func issueURLMax(goos string) int {
	if goos == "windows" {
		return 2000
	}
	return 8000
}

// issueCut ends a body that did not fit in the link. The caller puts the
// whole of it on the clipboard.
const issueCut = "\n\n（内容较长，链接放不下。完整内容已复制到剪贴板，请粘贴到这里替换上面的内容。）\n"

// Issue is a GitHub issue written out in full before anything opens: what
// the window shows the user is what the link and the clipboard carry.
// Nothing is sent by Alcove; the user submits it in their browser.
type Issue struct {
	Title  string
	Labels string
	Body   string // Markdown
}

// Text is the issue as the user reads and copies it.
func (i Issue) Text() string { return i.Title + "\n\n" + i.Body }

// URL is the link that opens the issue's form filled in, and whether the
// body was cut to fit in it.
func (i Issue) URL() (string, bool) { return i.url(issueURLMax(runtime.GOOS)) }

func (i Issue) url(limit int) (string, bool) {
	build := func(body string) string {
		q := url.Values{"title": {i.Title}, "labels": {i.Labels}, "body": {body}}
		return "https://github.com/" + DefaultIssueRepo + "/issues/new?" + q.Encode()
	}
	if u := build(i.Body); len(u) <= limit {
		return u, false
	}
	// The longest start that fits once encoded (a Chinese character is nine
	// bytes there).
	r := []rune(i.Body)
	lo, hi := 0, len(r)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if len(build(cutBody(r[:mid]))) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return build(cutBody(r[:lo])), true
}

// cutBody closes the code block a cut went through and says it was cut.
func cutBody(r []rune) string {
	s := strings.TrimRight(string(r), "`\n ")
	if strings.Count(s, "\n```")%2 == 1 {
		s += "\n```"
	}
	return s + issueCut
}

// fenced is text in a code block no line of it can close.
func fenced(text string) string {
	return "```text\n" + strings.ReplaceAll(strings.TrimSpace(text), "```", "'''") + "\n```\n"
}

// publicText is raw with everything taken out that a public issue must not
// carry. Without the stored keys a key cannot be told from other text: an
// error, and no text, then.
func (a *App) publicText(raw string) (string, int, error) {
	secrets, err := a.secretValues()
	if err != nil {
		return "", 0, err
	}
	home, _ := os.UserHomeDir()
	o := diag.PublicOptions{Secrets: secrets, Home: home}
	if a.Identity != nil {
		o.Names = append(o.Names, a.Identity.Device, DeviceTitle(a.Identity.Device))
	}
	if h, err := os.Hostname(); err == nil {
		o.Names = append(o.Names, h, strings.TrimSuffix(h, ".local"))
	}
	if u, err := user.Current(); err == nil {
		// DOMAIN\name on Windows.
		o.Names = append(o.Names, u.Name, u.Username[strings.LastIndex(u.Username, `\`)+1:])
	}
	if wss, err := a.Workspaces.All(); err == nil {
		for _, w := range wss {
			o.Projects = append(o.Projects, w.Dir)
			// Not the names Alcove's own log lines and traces are full of.
			if n := strings.ToLower(w.Name); n != "alcove" && n != "precinct-alcove" {
				o.Names = append(o.Names, w.Name)
			}
		}
	}
	text, n := diag.RedactPublic(raw, o)
	return text, n, nil
}

// sharedRoot is the data directory the process itself logs and locks in.
// The window of a resident host has an Alcove of its own in
// <data>/host/window (cmd/alcove/main.go), but its logs are <data>'s.
func (a *App) sharedRoot() string {
	root := filepath.Clean(a.Layout.Root)
	if a.HostWindow() {
		return filepath.Dir(filepath.Dir(root))
	}
	return root
}

// HostWindow reports whether this Alcove only drives the window of a
// resident host.
func (a *App) HostWindow() bool {
	root := filepath.Clean(a.Layout.Root)
	return filepath.Base(root) == "window" && filepath.Base(filepath.Dir(root)) == "host"
}
