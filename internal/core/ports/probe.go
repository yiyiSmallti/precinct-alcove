package ports

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	probeTimeout    = 1500 * time.Millisecond
	maxPageBytes    = 256 * 1024
	maxFaviconBytes = 64 * 1024
	maxRedirects    = 3
	maxTitleRunes   = 120
)

// PageProbe is the metadata read from a loopback web page.
type PageProbe struct {
	Title          string `json:"title,omitempty"`
	FaviconDataURL string `json:"faviconDataUrl,omitempty"`
}

var (
	probeClient = &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- loopback development TLS may be self-signed; only metadata is read
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	linkTagPattern    = regexp.MustCompile(`(?i)<link\b`)
	linkAttrPattern   = regexp.MustCompile(`(?:^|\s)([^\s"'<>/=]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	titleOpenPattern  = regexp.MustCompile(`(?i)<title\b`)
	titleClosePattern = regexp.MustCompile(`(?i)</title>`)
)

var loopbackProbeHosts = map[string]bool{
	"localhost": true,
	"127.0.0.1": true,
	"0.0.0.0":   true,
	"::1":       true,
	"::":        true,
}

type probeResponse struct {
	status      int
	location    string
	contentType string
	body        []byte
}

// ProbePage reads the title (and favicon) of the HTTP page a loopback port
// serves. Only loopback hosts, same-origin redirects and 2xx HTML responses
// count as a page.
func ProbePage(ctx context.Context, host string, port int, protocol Protocol) (PageProbe, bool) {
	origin := loopbackOrigin(host, port, protocol)
	if origin == "" {
		return PageProbe{}, false
	}
	current, err := url.Parse(origin + "/")
	if err != nil {
		return PageProbe{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for redirects := 0; redirects <= maxRedirects; redirects++ {
		if ctx.Err() != nil {
			return PageProbe{}, false
		}
		response := fetchLoopback(ctx, current, maxPageBytes)
		if response == nil {
			return PageProbe{}, false
		}
		if response.status >= 300 && response.status < 400 && response.location != "" {
			next, err := current.Parse(response.location)
			if err != nil || !sameOrigin(current, next) {
				return PageProbe{}, false
			}
			current = next
			continue
		}
		if response.status < 200 || response.status >= 300 {
			return PageProbe{}, false
		}
		if !strings.Contains(strings.ToLower(response.contentType), "text/html") {
			return PageProbe{}, false
		}
		page := string(response.body)
		title := extractHTMLTitle(page)
		return PageProbe{Title: title, FaviconDataURL: fetchFaviconDataURL(ctx, page, current)}, true
	}
	return PageProbe{}, false
}

func loopbackOrigin(host string, port int, protocol Protocol) string {
	bare := strings.ToLower(strings.Trim(host, "[]"))
	if !loopbackProbeHosts[bare] || port < 1 || port > 65535 {
		return ""
	}
	connectHost := bare
	switch bare {
	case "0.0.0.0":
		connectHost = "127.0.0.1"
	case "::":
		connectHost = "::1"
	}
	urlHost := connectHost
	if strings.Contains(connectHost, ":") {
		urlHost = "[" + connectHost + "]"
	}
	scheme := "http"
	if protocol == ProtocolHTTPS {
		scheme = "https"
	}
	return scheme + "://" + urlHost + ":" + strconv.Itoa(port)
}

func fetchLoopback(ctx context.Context, target *url.URL, maxBytes int64) *probeResponse {
	requestCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Accept", "text/html,image/*;q=0.9,*/*;q=0.8")
	response, err := probeClient.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	result := &probeResponse{
		status:      response.StatusCode,
		location:    response.Header.Get("Location"),
		contentType: response.Header.Get("Content-Type"),
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes))
		if err != nil {
			return nil
		}
		result.body = body
	}
	return result
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || a.Scheme != b.Scheme {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(parsed *url.URL) string {
	if port := parsed.Port(); port != "" {
		return port
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return "443"
	}
	return "80"
}

func extractHTMLTitle(page string) string {
	open := titleOpenPattern.FindStringIndex(page)
	if open == nil {
		return ""
	}
	tagEnd := strings.IndexByte(page[open[1]:], '>')
	if tagEnd == -1 {
		return ""
	}
	contentStart := open[1] + tagEnd + 1
	closeLoc := titleClosePattern.FindStringIndex(page[contentStart:])
	if closeLoc == nil {
		return ""
	}
	raw := page[contentStart : contentStart+closeLoc[0]]
	return truncateRunes(normalizeHTMLText(raw), maxTitleRunes)
}

func normalizeHTMLText(text string) string {
	decoded := html.UnescapeString(text)
	return strings.Join(strings.Fields(decoded), " ")
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for index := range text {
		if count == limit {
			return text[:index]
		}
		count++
	}
	return text
}

func findIconHref(page string) string {
	searchFrom := 0
	for searchFrom < len(page) {
		loc := linkTagPattern.FindStringIndex(page[searchFrom:])
		if loc == nil {
			return ""
		}
		tagStart := searchFrom + loc[1]
		tagEnd := htmlStartTagEnd(page, tagStart)
		if tagEnd == -1 {
			return ""
		}
		attrs := parseTagAttributes(page[tagStart:tagEnd])
		relations := strings.Fields(strings.ToLower(attrs["rel"]))
		hasIcon := false
		for _, rel := range relations {
			if rel == "icon" {
				hasIcon = true
				break
			}
		}
		if hasIcon && attrs["href"] != "" {
			return html.UnescapeString(attrs["href"])
		}
		searchFrom = tagEnd + 1
	}
	return ""
}

func htmlStartTagEnd(page string, from int) int {
	var quote byte
	for index := from; index < len(page); index++ {
		ch := page[index]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '>':
			return index
		}
	}
	return -1
}

func parseTagAttributes(tag string) map[string]string {
	attrs := map[string]string{}
	for _, match := range linkAttrPattern.FindAllStringSubmatch(tag, -1) {
		if len(match) < 5 {
			continue
		}
		value := match[2]
		if match[3] != "" {
			value = match[3]
		} else if match[4] != "" {
			value = match[4]
		}
		attrs[strings.ToLower(match[1])] = value
	}
	return attrs
}

func fetchFaviconDataURL(ctx context.Context, page string, pageURL *url.URL) string {
	href := findIconHref(page)
	if href == "" {
		href = "/favicon.ico"
	}
	if strings.HasPrefix(href, "data:image/") {
		if len(href) <= maxFaviconBytes*2 {
			return href
		}
		return ""
	}
	iconURL, err := pageURL.Parse(href)
	if err != nil || !sameOrigin(iconURL, pageURL) {
		return ""
	}
	response := fetchLoopback(ctx, iconURL, maxFaviconBytes+1)
	if response == nil || response.status != http.StatusOK || len(response.body) == 0 || len(response.body) > maxFaviconBytes {
		return ""
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(response.contentType, ";", 2)[0]))
	untyped := mediaType == "" || mediaType == "application/octet-stream"
	imageType := ""
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		imageType = mediaType
	case untyped && strings.HasSuffix(strings.ToLower(iconURL.Path), ".ico"):
		imageType = "image/x-icon"
	}
	if imageType == "" {
		return ""
	}
	return "data:" + imageType + ";base64," + base64.StdEncoding.EncodeToString(response.body)
}
