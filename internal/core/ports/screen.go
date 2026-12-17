package ports

import (
	"strings"
	"time"
)

// screenInterval is how often WatchScreen reads the screen.
const screenInterval = 500 * time.Millisecond

// ScreenURLs finds the URLs newly printed on a terminal whose raw output
// cannot be read, from the text of its screen and scrollback. Text that is
// only redrawn or scrolled names the same URLs as before and gives nothing,
// so an address whose server is long gone is not announced again.
type ScreenURLs struct {
	prev    string
	settled bool
	counts  map[string]int
}

// Feed takes the terminal's text now and returns the URLs that appear in it
// more often than they did, one a line, "" when there are none. An address
// on the last line may still be being written: it counts once the text
// stayed the same from one call to the next.
func (u *ScreenURLs) Feed(text string) string {
	same := u.counts != nil && text == u.prev
	if same && u.settled {
		return ""
	}
	u.settled, u.prev = same, text
	found, counts := countURLs(text)
	if !same {
		_, last := countURLs(text[strings.LastIndexByte(text, '\n')+1:])
		for url, n := range last {
			if counts[url] > u.counts[url] {
				counts[url] = max(u.counts[url], counts[url]-n)
			}
		}
	}
	var out strings.Builder
	for _, url := range found {
		if counts[url] > u.counts[url] {
			out.WriteString(url)
			out.WriteByte('\n')
		}
	}
	u.counts = counts
	return out.String()
}

// countURLs lists the distinct URLs in text, in order, and how often each
// appears.
func countURLs(text string) ([]string, map[string]int) {
	counts := map[string]int{}
	var found []string
	if !mayContainHTTPURL(text) {
		return nil, counts
	}
	for _, parsed := range ExtractURLCandidates(text) {
		url := parsed.String()
		if counts[url] == 0 {
			found = append(found, url)
		}
		counts[url]++
	}
	return found, counts
}

// WatchScreen hands ingest the URLs newly printed on a terminal, read from
// its text, until done is closed.
func WatchScreen(done <-chan struct{}, text func() string, ingest func(string)) {
	ticker := time.NewTicker(screenInterval)
	defer ticker.Stop()
	var urls ScreenURLs
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if found := urls.Feed(text()); found != "" {
				ingest(found)
			}
		}
	}
}
