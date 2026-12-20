package ports

import (
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	perPTYBufferLimit   = 4096
	pendingPreBindLimit = 16 * 1024
	maxPendingEntries   = 32
	maxCacheEntries     = 256
	maxScanSnapshots    = 512
	urlCandidateLimit   = 2048
	defaultHTTPPort     = 80
	defaultHTTPSPort    = 443
)

// HostKind says how a printed host relates to this computer.
type HostKind string

const (
	HostCustom    HostKind = "custom"
	HostLoopback  HostKind = "loopback"
	HostPrivateIP HostKind = "private-ip"
	HostPublicIP  HostKind = "public-ip"
)

// AdvertisedURL is an origin a workspace's terminal printed, remembered so
// the scanner can label the real listener with the address people use.
type AdvertisedURL struct {
	Origin               string    `json:"origin"`
	Host                 string    `json:"host"`
	HostKind             HostKind  `json:"hostKind"`
	Protocol             Protocol  `json:"protocol"`
	Port                 int       `json:"port"`
	PTYID                string    `json:"ptyId"`
	LastSeenAt           time.Time `json:"lastSeenAt"`
	ValidatedListenerPID int       `json:"validatedListenerPid,omitempty"`
}

// URLChangeEvent says a workspace's advertised URL for a port changed.
type URLChangeEvent struct {
	WorktreeID string `json:"worktreeId"`
	Port       int    `json:"port"`
}

// ListenerObservation is one listener seen on a workspace during a scan.
type ListenerObservation struct {
	Port int
	PID  int
}

type cacheKey struct {
	worktreeID string
	port       int
}

type listenerScanState struct {
	present bool
	pid     int
	hasPID  bool
}

var (
	oscPattern          = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	cursorMovePattern   = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[CDGHf]")
	csiPattern          = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	escapePattern       = regexp.MustCompile("\x1b[ -/]*[0-~]")
	controlPattern      = regexp.MustCompile("[\x00-\x08\x0b-\x1f\x7f]")
	urlCandidatePattern = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"'` + "`" + `]+`)
)

var urlTrailingTrim = ".,;:!?)]}>'\"`"

// PtyBuffer keeps a terminal's incomplete line across chunks so a URL split
// by a read is still found, and finalizes through the last line break.
type PtyBuffer struct {
	raw string
}

// Ingest appends chunk and returns the cleaned text finalized through the
// last line break, or "" while the buffered text has no complete line.
func (b *PtyBuffer) Ingest(chunk string) string {
	hasLineBreak := strings.ContainsAny(chunk, "\r\n")
	switch {
	case len(chunk) >= perPTYBufferLimit:
		b.raw = tailBytes(chunk, perPTYBufferLimit)
	case len(b.raw)+len(chunk) > perPTYBufferLimit:
		b.raw = tailBytes(b.raw, perPTYBufferLimit-len(chunk)) + chunk
	default:
		b.raw += chunk
	}
	if !hasLineBreak {
		return ""
	}
	lastNewline := -1
	for i := len(b.raw) - 1; i >= 0; i-- {
		if b.raw[i] == '\n' || b.raw[i] == '\r' {
			lastNewline = i
			break
		}
	}
	if lastNewline == -1 {
		return ""
	}
	finalized := b.raw[:lastNewline+1]
	b.raw = b.raw[lastNewline+1:]
	if !mayContainHTTPURL(finalized) {
		return ""
	}
	return stripTerminalControls(finalized)
}

func tailBytes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && s[start]&0xc0 == 0x80 {
		start++
	}
	return s[start:]
}

func mayContainHTTPURL(text string) bool {
	return strings.ContainsAny(text, "hH") &&
		strings.ContainsAny(text, "tT") &&
		strings.ContainsAny(text, "pP") &&
		strings.Contains(text, ":") &&
		strings.Contains(text, "/")
}

// StripTerminalControls turns cursor rewrites into line breaks and removes
// ANSI escapes and control bytes that would break a URL printed to a PTY.
func StripTerminalControls(text string) string {
	return stripTerminalControls(text)
}

func stripTerminalControls(text string) string {
	out := text
	if strings.Contains(out, "\r") {
		out = strings.ReplaceAll(out, "\r\n", "\n")
		out = strings.ReplaceAll(out, "\r", "\n")
	}
	if strings.Contains(out, "\x1b") {
		out = oscPattern.ReplaceAllString(out, "")
		out = cursorMovePattern.ReplaceAllString(out, "[")
		out = csiPattern.ReplaceAllString(out, "")
		out = escapePattern.ReplaceAllString(out, "")
	}
	return controlPattern.ReplaceAllString(out, "")
}

// ExtractURLCandidates pulls http(s) URLs from cleaned terminal text,
// trimming sentence punctuation and restoring a closing bracket that closed
// an IPv6 host.
func ExtractURLCandidates(cleaned string) []*url.URL {
	matches := urlCandidatePattern.FindAllString(cleaned, -1)
	results := make([]*url.URL, 0, len(matches))
	for _, match := range matches {
		if len(match) > urlCandidateLimit {
			continue
		}
		candidate := match
		for len(candidate) > 0 && strings.ContainsRune(urlTrailingTrim, rune(candidate[len(candidate)-1])) {
			candidate = candidate[:len(candidate)-1]
		}
		parsed := parseHTTPURL(candidate)
		if parsed == nil && len(candidate) < len(match) && match[len(candidate)] == ']' {
			parsed = parseHTTPURL(candidate + "]")
		}
		if parsed != nil {
			results = append(results, parsed)
		}
	}
	return results
}

func parseHTTPURL(candidate string) *url.URL {
	parsed, err := url.Parse(candidate)
	if err != nil {
		return nil
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil
	}
	if parsed.Hostname() == "" {
		return nil
	}
	return parsed
}

// ClassifyHost sorts a URL host by how it reaches this computer.
func ClassifyHost(hostname string) HostKind {
	lower := strings.ToLower(strings.Trim(hostname, "[]"))
	if lower == "localhost" || lower == "::1" || isCanonicalIPv4Loopback(lower) {
		return HostLoopback
	}
	if isIPv4(lower) {
		if isPrivateIPv4(lower) {
			return HostPrivateIP
		}
		return HostPublicIP
	}
	if isIPv6Text(lower) {
		if isPrivateIPv6(lower) {
			return HostPrivateIP
		}
		return HostPublicIP
	}
	return HostCustom
}

func isCanonicalIPv4Loopback(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return false
		}
		if len(part) > 1 && part[0] == '0' {
			return false
		}
		if len(part) == 3 && part > "255" {
			return false
		}
	}
	return parts[0] == "127"
}

func isIPv4(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return false
		}
		n, _ := strconv.Atoi(part)
		if n > 255 {
			return false
		}
	}
	return true
}

func isPrivateIPv4(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return false
	}
	a, _ := strconv.Atoi(parts[0])
	b, _ := strconv.Atoi(parts[1])
	switch {
	case a == 10:
		return true
	case a == 172 && b >= 16 && b <= 31:
		return true
	case a == 192 && b == 168:
		return true
	case a == 169 && b == 254:
		return true
	}
	return false
}

func isIPv6Text(value string) bool {
	if !strings.Contains(value, ":") {
		return false
	}
	for _, r := range value {
		if !strings.ContainsRune("0123456789abcdef:", r) {
			return false
		}
	}
	return true
}

func isPrivateIPv6(host string) bool {
	if !strings.Contains(host, ":") {
		return false
	}
	first := strings.SplitN(host, ":", 2)[0]
	if first == "" {
		return false
	}
	value, err := strconv.ParseUint(first, 16, 16)
	if err != nil {
		return false
	}
	return (value&0xfe00) == 0xfc00 || (value&0xffc0) == 0xfe80
}

// IsUnspecifiedHost reports whether hostname is a wildcard bind address.
func IsUnspecifiedHost(hostname string) bool {
	stripped := strings.ToLower(strings.Trim(hostname, "[]"))
	return stripped == "0.0.0.0" || stripped == "::" || stripped == "*"
}

func hostKindScore(kind HostKind) int {
	switch kind {
	case HostCustom:
		return 3
	case HostLoopback:
		return 2
	case HostPrivateIP:
		return 1
	default:
		return 0
	}
}

func shouldReplace(existing, candidate AdvertisedURL) bool {
	oldScore := hostKindScore(existing.HostKind)
	newScore := hostKindScore(candidate.HostKind)
	if newScore != oldScore {
		return newScore > oldScore
	}
	if existing.Protocol != candidate.Protocol {
		return candidate.Protocol == ProtocolHTTPS
	}
	return !candidate.LastSeenAt.Before(existing.LastSeenAt)
}

func isDefaultPort(protocol Protocol, port int) bool {
	return (protocol == ProtocolHTTP && port == 80) || (protocol == ProtocolHTTPS && port == 443)
}

func formatHostForOrigin(parsed *url.URL) string {
	host := parsed.Hostname()
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]"
	}
	return host
}

func observedListenersByPort(observations []ListenerObservation) map[int]listenerScanState {
	observed := make(map[int]listenerScanState, len(observations))
	for _, obs := range observations {
		state := listenerScanState{present: true, pid: obs.PID, hasPID: obs.PID > 0}
		existing, ok := observed[obs.Port]
		if !ok {
			observed[obs.Port] = state
			continue
		}
		if existing.pid != state.pid || !existing.hasPID || !state.hasPID {
			observed[obs.Port] = listenerScanState{present: true}
		}
	}
	return observed
}

func scanStateChanged(previous, current listenerScanState) bool {
	if previous.present != current.present {
		return true
	}
	if !previous.present || !current.present {
		return false
	}
	return previous.hasPID && current.hasPID && previous.pid != current.pid
}

func dedupeChangeEvents(events []URLChangeEvent) []URLChangeEvent {
	seen := make(map[cacheKey]bool, len(events))
	deduped := make([]URLChangeEvent, 0, len(events))
	for _, event := range events {
		key := cacheKey{worktreeID: event.WorktreeID, port: event.Port}
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, event)
	}
	return deduped
}

// URLWatcher observes terminal output, remembers the origins each workspace
// printed, and reconciles them against the listeners found by a scan.
type URLWatcher struct {
	mu                      sync.Mutex
	buffers                 map[string]*PtyBuffer
	ptyToWorktree           map[string]string
	pending                 map[string]string
	pendingOrder            []string
	cache                   map[cacheKey]AdvertisedURL
	scanSnapshots           map[string]map[int]listenerScanState
	scanSnapshotOrder       []string
	validationBaselines     map[cacheKey]listenerScanState
	startupAbsentAllowances map[cacheKey]bool
	listeners               map[int]func(URLChangeEvent)
	nextListener            int
	now                     func() time.Time
	maxCacheEntries         int
}

// NewURLWatcher makes a watcher; now defaults to time.Now.
func NewURLWatcher(now func() time.Time) *URLWatcher {
	if now == nil {
		now = time.Now
	}
	return &URLWatcher{
		buffers:                 map[string]*PtyBuffer{},
		ptyToWorktree:           map[string]string{},
		pending:                 map[string]string{},
		cache:                   map[cacheKey]AdvertisedURL{},
		scanSnapshots:           map[string]map[int]listenerScanState{},
		validationBaselines:     map[cacheKey]listenerScanState{},
		startupAbsentAllowances: map[cacheKey]bool{},
		listeners:               map[int]func(URLChangeEvent){},
		now:                     now,
		maxCacheEntries:         maxCacheEntries,
	}
}

// OnDidChange calls listener after a cached URL changes; the returned
// function stops it.
func (w *URLWatcher) OnDidChange(listener func(URLChangeEvent)) func() {
	w.mu.Lock()
	id := w.nextListener
	w.nextListener++
	w.listeners[id] = listener
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		delete(w.listeners, id)
		w.mu.Unlock()
	}
}

func (w *URLWatcher) emit(events []URLChangeEvent) {
	if len(events) == 0 {
		return
	}
	w.mu.Lock()
	listeners := make([]func(URLChangeEvent), 0, len(w.listeners))
	for _, listener := range w.listeners {
		listeners = append(listeners, listener)
	}
	w.mu.Unlock()
	for _, event := range dedupeChangeEvents(events) {
		for _, listener := range listeners {
			if listener != nil {
				listener(event)
			}
		}
	}
}

// BindPTY ties a pseudo-terminal to the workspace whose URL cache it feeds.
func (w *URLWatcher) BindPTY(ptyID, worktreeID string) {
	if ptyID == "" || worktreeID == "" {
		return
	}
	w.mu.Lock()
	pending, hasPending := w.pending[ptyID]
	if w.ptyToWorktree[ptyID] == worktreeID && !hasPending {
		w.mu.Unlock()
		return
	}
	w.ptyToWorktree[ptyID] = worktreeID
	var events []URLChangeEvent
	if hasPending {
		w.removePendingLocked(ptyID)
		events = w.ingestLocked(ptyID, pending, w.now())
	}
	w.mu.Unlock()
	w.emit(events)
}

// UnbindPTY forgets a terminal and the URL cache entries it supplied.
func (w *URLWatcher) UnbindPTY(ptyID string) {
	w.mu.Lock()
	delete(w.ptyToWorktree, ptyID)
	delete(w.buffers, ptyID)
	w.removePendingLocked(ptyID)
	var events []URLChangeEvent
	for key, entry := range w.cache {
		if entry.PTYID != ptyID {
			continue
		}
		w.deleteCacheEntryLocked(key)
		events = append(events, URLChangeEvent{WorktreeID: key.worktreeID, Port: entry.Port})
	}
	w.mu.Unlock()
	w.emit(events)
}

// ForgetWorktree drops everything remembered for a workspace.
func (w *URLWatcher) ForgetWorktree(worktreeID string) {
	w.mu.Lock()
	for ptyID, bound := range w.ptyToWorktree {
		if bound != worktreeID {
			continue
		}
		delete(w.ptyToWorktree, ptyID)
		delete(w.buffers, ptyID)
		w.removePendingLocked(ptyID)
	}
	w.deleteSnapshotLocked(worktreeID)
	var events []URLChangeEvent
	for key, entry := range w.cache {
		if key.worktreeID != worktreeID {
			continue
		}
		w.deleteCacheEntryLocked(key)
		events = append(events, URLChangeEvent{WorktreeID: key.worktreeID, Port: entry.Port})
	}
	w.mu.Unlock()
	w.emit(events)
}

// Ingest feeds output of a pseudo-terminal. Without a binding the output is
// kept briefly and replayed by BindPTY.
func (w *URLWatcher) Ingest(ptyID, chunk string, now ...time.Time) {
	if ptyID == "" || chunk == "" {
		return
	}
	w.mu.Lock()
	if _, bound := w.ptyToWorktree[ptyID]; !bound {
		w.appendPendingLocked(ptyID, chunk)
		w.mu.Unlock()
		return
	}
	timestamp := w.now()
	if len(now) > 0 && !now[0].IsZero() {
		timestamp = now[0]
	}
	events := w.ingestLocked(ptyID, chunk, timestamp)
	w.mu.Unlock()
	w.emit(events)
}

func (w *URLWatcher) appendPendingLocked(ptyID, chunk string) {
	combined := w.pending[ptyID] + chunk
	merged := combined
	if len(merged) > pendingPreBindLimit {
		merged = tailBytes(merged, pendingPreBindLimit)
	}
	w.pending[ptyID] = merged
	for i, id := range w.pendingOrder {
		if id == ptyID {
			w.pendingOrder = append(w.pendingOrder[:i], w.pendingOrder[i+1:]...)
			break
		}
	}
	w.pendingOrder = append(w.pendingOrder, ptyID)
	for len(w.pending) > maxPendingEntries && len(w.pendingOrder) > 0 {
		oldest := w.pendingOrder[0]
		w.pendingOrder = w.pendingOrder[1:]
		delete(w.pending, oldest)
	}
}

func (w *URLWatcher) removePendingLocked(ptyID string) {
	if _, ok := w.pending[ptyID]; !ok {
		return
	}
	delete(w.pending, ptyID)
	for i, id := range w.pendingOrder {
		if id == ptyID {
			w.pendingOrder = append(w.pendingOrder[:i], w.pendingOrder[i+1:]...)
			break
		}
	}
}

func (w *URLWatcher) ingestLocked(ptyID, chunk string, timestamp time.Time) []URLChangeEvent {
	worktreeID := w.ptyToWorktree[ptyID]
	if worktreeID == "" {
		return nil
	}
	buffer := w.buffers[ptyID]
	if buffer == nil {
		buffer = &PtyBuffer{}
		w.buffers[ptyID] = buffer
	}
	finalized := buffer.Ingest(chunk)
	if finalized == "" {
		return nil
	}
	var events []URLChangeEvent
	for _, parsed := range ExtractURLCandidates(finalized) {
		events = append(events, w.considerLocked(parsed, ptyID, worktreeID, timestamp)...)
	}
	return events
}

func (w *URLWatcher) considerLocked(parsed *url.URL, ptyID, worktreeID string, timestamp time.Time) []URLChangeEvent {
	protocol := ProtocolHTTP
	if parsed.Scheme == "https" {
		protocol = ProtocolHTTPS
	}
	port := defaultHTTPPort
	if protocol == ProtocolHTTPS {
		port = defaultHTTPSPort
	}
	if parsed.Port() != "" {
		value, err := strconv.Atoi(parsed.Port())
		if err != nil || value <= 0 || value > 65535 {
			return nil
		}
		port = value
	}
	hostname := parsed.Hostname()
	if hostname == "" || IsUnspecifiedHost(hostname) {
		return nil
	}
	origin := string(protocol) + "://" + formatHostForOrigin(parsed)
	if !isDefaultPort(protocol, port) {
		origin += ":" + strconv.Itoa(port)
	}
	candidate := AdvertisedURL{
		Origin:     origin,
		Host:       hostname,
		HostKind:   ClassifyHost(hostname),
		Protocol:   protocol,
		Port:       port,
		PTYID:      ptyID,
		LastSeenAt: timestamp,
	}
	key := cacheKey{worktreeID: worktreeID, port: port}
	existing, found := w.cache[key]
	if found && !shouldReplace(existing, candidate) {
		existing.LastSeenAt = timestamp
		w.cache[key] = existing
		return nil
	}
	w.cache[key] = candidate
	if current, ok := w.currentScanStateLocked(worktreeID, port); ok {
		w.validationBaselines[key] = current
		if !current.present {
			w.startupAbsentAllowances[key] = true
		} else {
			delete(w.startupAbsentAllowances, key)
		}
	} else {
		delete(w.validationBaselines, key)
		w.startupAbsentAllowances[key] = true
	}
	events := w.enforceCacheLimitLocked()
	if !found || existing.Origin != candidate.Origin {
		events = append(events, URLChangeEvent{WorktreeID: worktreeID, Port: port})
	}
	return dedupeChangeEvents(events)
}

func (w *URLWatcher) enforceCacheLimitLocked() []URLChangeEvent {
	limit := w.maxCacheEntries
	if limit <= 0 {
		limit = maxCacheEntries
	}
	if len(w.cache) <= limit {
		return nil
	}
	type item struct {
		key   cacheKey
		entry AdvertisedURL
	}
	items := make([]item, 0, len(w.cache))
	for key, entry := range w.cache {
		items = append(items, item{key: key, entry: entry})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].entry.LastSeenAt.Before(items[j].entry.LastSeenAt)
	})
	overflow := len(w.cache) - limit
	events := make([]URLChangeEvent, 0, overflow)
	for i := 0; i < overflow; i++ {
		w.deleteCacheEntryLocked(items[i].key)
		events = append(events, URLChangeEvent{WorktreeID: items[i].key.worktreeID, Port: items[i].entry.Port})
	}
	return events
}

func (w *URLWatcher) deleteCacheEntryLocked(key cacheKey) {
	delete(w.cache, key)
	delete(w.validationBaselines, key)
	delete(w.startupAbsentAllowances, key)
}

func (w *URLWatcher) deleteSnapshotLocked(worktreeID string) {
	if _, ok := w.scanSnapshots[worktreeID]; !ok {
		return
	}
	delete(w.scanSnapshots, worktreeID)
	for i, id := range w.scanSnapshotOrder {
		if id == worktreeID {
			w.scanSnapshotOrder = append(w.scanSnapshotOrder[:i], w.scanSnapshotOrder[i+1:]...)
			break
		}
	}
}

func (w *URLWatcher) currentScanStateLocked(worktreeID string, port int) (listenerScanState, bool) {
	snapshot, ok := w.scanSnapshots[worktreeID]
	if !ok {
		return listenerScanState{}, false
	}
	if state, found := snapshot[port]; found {
		return state, true
	}
	return listenerScanState{present: false}, true
}

// Lookup returns the advertised URL for a workspace's port. A known listener
// PID is pinned on first lookup and invalidates the cache when it changes.
func (w *URLWatcher) Lookup(worktreeID string, port int, currentListenerPID int) *AdvertisedURL {
	key := cacheKey{worktreeID: worktreeID, port: port}
	w.mu.Lock()
	entry, ok := w.cache[key]
	var event *URLChangeEvent
	if ok && currentListenerPID > 0 {
		if entry.ValidatedListenerPID == 0 {
			entry.ValidatedListenerPID = currentListenerPID
			w.cache[key] = entry
		} else if entry.ValidatedListenerPID != currentListenerPID {
			w.deleteCacheEntryLocked(key)
			event = &URLChangeEvent{WorktreeID: worktreeID, Port: port}
			ok = false
		}
	}
	var result *AdvertisedURL
	if ok {
		copyEntry := entry
		result = &copyEntry
	}
	w.mu.Unlock()
	if event != nil {
		w.emit([]URLChangeEvent{*event})
	}
	return result
}

// LookupBest picks the best advertised URL across several workspaces for the
// same port and evicts entries whose validated listener PID changed.
func (w *URLWatcher) LookupBest(worktreeIDs []string, port int, currentListenerPID int) *AdvertisedURL {
	w.mu.Lock()
	var best *AdvertisedURL
	var bestID string
	var emitted []URLChangeEvent
	for _, worktreeID := range worktreeIDs {
		key := cacheKey{worktreeID: worktreeID, port: port}
		entry, ok := w.cache[key]
		if !ok {
			continue
		}
		if currentListenerPID > 0 && entry.ValidatedListenerPID != 0 && entry.ValidatedListenerPID != currentListenerPID {
			w.deleteCacheEntryLocked(key)
			emitted = append(emitted, URLChangeEvent{WorktreeID: worktreeID, Port: port})
			continue
		}
		if best == nil || shouldReplace(*best, entry) {
			copyEntry := entry
			best = &copyEntry
			bestID = worktreeID
		}
	}
	if best != nil && currentListenerPID > 0 && best.ValidatedListenerPID == 0 {
		key := cacheKey{worktreeID: bestID, port: port}
		entry := w.cache[key]
		entry.ValidatedListenerPID = currentListenerPID
		w.cache[key] = entry
		delete(w.validationBaselines, key)
		delete(w.startupAbsentAllowances, key)
		best.ValidatedListenerPID = currentListenerPID
	}
	w.mu.Unlock()
	if len(emitted) > 0 {
		w.emit(emitted)
	}
	return best
}

// Invalidate drops a remembered URL and its scan baseline.
func (w *URLWatcher) Invalidate(worktreeID string, port int) {
	key := cacheKey{worktreeID: worktreeID, port: port}
	w.mu.Lock()
	_, had := w.cache[key]
	w.deleteCacheEntryLocked(key)
	w.mu.Unlock()
	if had {
		w.emit([]URLChangeEvent{{WorktreeID: worktreeID, Port: port}})
	}
}

// ReconcileScan records the listeners of one workspace-set scan and evicts
// stale URLs.
func (w *URLWatcher) ReconcileScan(worktreeIDs []string, observations []ListenerObservation) {
	observedByPort := observedListenersByPort(observations)
	byWorkspace := make(map[string][]ListenerObservation, len(worktreeIDs))
	for _, id := range worktreeIDs {
		byWorkspace[id] = nil
	}
	for port, state := range observedByPort {
		pid := 0
		if state.hasPID {
			pid = state.pid
		}
		for _, id := range worktreeIDs {
			byWorkspace[id] = append(byWorkspace[id], ListenerObservation{Port: port, PID: pid})
		}
	}
	w.ReconcileWorkspaces(byWorkspace)
}

// ReconcileWorkspaces records each workspace's listeners from a fresh scan
// and evicts URLs whose listener vanished or changed process.
func (w *URLWatcher) ReconcileWorkspaces(observations map[string][]ListenerObservation) {
	normalized := make(map[string]map[int]listenerScanState, len(observations))
	for id, listeners := range observations {
		normalized[id] = observedListenersByPort(listeners)
	}
	w.mu.Lock()
	var removed []URLChangeEvent
	for key, entry := range w.cache {
		observedByPort, ok := normalized[key.worktreeID]
		if !ok {
			continue
		}
		current := listenerScanState{present: false}
		if state, found := observedByPort[entry.Port]; found {
			current = state
		}
		if w.shouldEvictLocked(key, entry, current) {
			w.deleteCacheEntryLocked(key)
			removed = append(removed, URLChangeEvent{WorktreeID: key.worktreeID, Port: entry.Port})
		} else if entry.ValidatedListenerPID == 0 {
			w.validationBaselines[key] = current
		}
	}
	for id, observedByPort := range normalized {
		w.deleteSnapshotLocked(id)
		if len(observedByPort) > 0 {
			w.scanSnapshots[id] = observedByPort
			w.scanSnapshotOrder = append(w.scanSnapshotOrder, id)
		}
	}
	for len(w.scanSnapshotOrder) > maxScanSnapshots {
		oldest := w.scanSnapshotOrder[0]
		w.scanSnapshotOrder = w.scanSnapshotOrder[1:]
		delete(w.scanSnapshots, oldest)
	}
	w.mu.Unlock()
	w.emit(removed)
}

func (w *URLWatcher) shouldEvictLocked(key cacheKey, entry AdvertisedURL, current listenerScanState) bool {
	baseline, hasBaseline := w.validationBaselines[key]
	if !current.present {
		if entry.ValidatedListenerPID == 0 && !(hasBaseline && baseline.present) && w.startupAbsentAllowances[key] {
			delete(w.startupAbsentAllowances, key)
			return false
		}
		return true
	}
	if entry.ValidatedListenerPID != 0 && current.hasPID && entry.ValidatedListenerPID != current.pid {
		return true
	}
	if hasBaseline && !baseline.present {
		delete(w.startupAbsentAllowances, key)
		return false
	}
	return entry.ValidatedListenerPID == 0 && hasBaseline && scanStateChanged(baseline, current)
}

// GetTrackedWorktreeIDs returns the workspaces the watcher still knows about.
func (w *URLWatcher) GetTrackedWorktreeIDs() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(map[string]bool, len(w.scanSnapshots)+len(w.cache))
	out := make([]string, 0, len(w.scanSnapshots)+len(w.cache))
	for id := range w.scanSnapshots {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for key := range w.cache {
		if !seen[key.worktreeID] {
			seen[key.worktreeID] = true
			out = append(out, key.worktreeID)
		}
	}
	return out
}

// Clear forgets every binding, cache entry, and scan baseline.
func (w *URLWatcher) Clear() {
	w.mu.Lock()
	w.buffers = map[string]*PtyBuffer{}
	w.ptyToWorktree = map[string]string{}
	w.pending = map[string]string{}
	w.pendingOrder = nil
	w.cache = map[cacheKey]AdvertisedURL{}
	w.scanSnapshots = map[string]map[int]listenerScanState{}
	w.scanSnapshotOrder = nil
	w.validationBaselines = map[cacheKey]listenerScanState{}
	w.startupAbsentAllowances = map[cacheKey]bool{}
	w.mu.Unlock()
}
