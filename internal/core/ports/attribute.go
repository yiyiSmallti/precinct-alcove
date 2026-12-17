package ports

import (
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

var containerProcessPattern = regexp.MustCompile(`\b(com\.[\w.-]+\.backend|com\.container\w*|container\w*)\b`)

var httpPorts = map[int]bool{
	80: true, 3000: true, 3001: true, 4200: true, 5000: true,
	5173: true, 5174: true, 8000: true, 8080: true, 8888: true,
}

var httpsPorts = map[int]bool{443: true, 8443: true}

// InferProtocol guesses whether a port speaks HTTP or HTTPS from its number.
func InferProtocol(port int) Protocol {
	if httpsPorts[port] {
		return ProtocolHTTPS
	}
	if httpPorts[port] {
		return ProtocolHTTP
	}
	return ProtocolUnknown
}

type normalizedTarget struct {
	target Target
	path   string
	order  int
}

func normalizeComparablePath(input string) string {
	if input == "" {
		return ""
	}
	cleaned := filepath.Clean(input)
	if strings.HasPrefix(input, "/") {
		cleaned = path.Clean(input)
	}
	return normalizeComparableText(cleaned)
}

func normalizeComparableText(input string) string {
	if runtime.GOOS == "windows" {
		input = strings.ReplaceAll(input, `\`, "/")
		input = collapseSlashes(input)
		return strings.ToLower(input)
	}
	return collapseSlashes(input)
}

func collapseSlashes(s string) string {
	if !strings.Contains(s, "//") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func normalizeTargets(targets []Target) ([]normalizedTarget, map[int]int) {
	normalized := make([]normalizedTarget, 0, len(targets))
	terminal := map[int]int{}
	for i, t := range targets {
		for _, pid := range t.TerminalPIDs {
			if pid > 0 {
				terminal[pid] = i
			}
		}
		if strings.TrimSpace(t.Path) == "" {
			continue
		}
		normalized = append(normalized, normalizedTarget{target: t, path: normalizeComparablePath(t.Path), order: i})
	}
	return normalized, terminal
}

func betterPathMatch(best *normalizedTarget, candidate *normalizedTarget) *normalizedTarget {
	if candidate == nil {
		return best
	}
	if best == nil ||
		len(candidate.path) > len(best.path) ||
		(len(candidate.path) == len(best.path) && candidate.order < best.order) {
		return candidate
	}
	return best
}

func matchCwd(normalized []normalizedTarget, cwd string) *normalizedTarget {
	cwd = normalizeComparablePath(cwd)
	if cwd == "" {
		return nil
	}
	var best *normalizedTarget
	for i := range normalized {
		candidate := &normalized[i]
		if pathPrefixMatch(candidate.path, cwd) {
			best = betterPathMatch(best, candidate)
		}
	}
	return best
}

func pathPrefixMatch(prefix, full string) bool {
	if prefix == "" || len(prefix) > len(full) || !strings.HasPrefix(full, prefix) {
		return false
	}
	if len(prefix) == len(full) || strings.HasSuffix(prefix, "/") {
		return true
	}
	return full[len(prefix)] == '/'
}

func matchCommand(normalized []normalizedTarget, command string) *normalizedTarget {
	command = normalizeComparableText(command)
	if command == "" {
		return nil
	}
	var best *normalizedTarget
	for i := range normalized {
		candidate := &normalized[i]
		if candidate.path == "" {
			continue
		}
		for from := 0; from < len(command); {
			at := strings.Index(command[from:], candidate.path)
			if at < 0 {
				break
			}
			at += from
			end := at + len(candidate.path)
			if isPathStartBoundary(command, at) && isCommandEndBoundary(command, end) {
				best = betterPathMatch(best, candidate)
				break
			}
			from = at + 1
		}
	}
	return best
}

func isPathStartBoundary(text string, index int) bool {
	if index <= 0 {
		return index == 0
	}
	r, _ := utf8.DecodeLastRuneInString(text[:index])
	if r < 128 {
		return r == ' ' || (r >= 9 && r <= 13) || r == '"' || r == '\'' || r == '='
	}
	return unicode.IsSpace(r)
}

func isCommandEndBoundary(text string, index int) bool {
	if index >= len(text) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[index:])
	if r < 128 {
		return r == ' ' || (r >= 9 && r <= 13) || r == '"' || r == '\'' || r == '/' || r == ':'
	}
	return unicode.IsSpace(r)
}

func terminalTargetFor(pid int, procs map[int]Process, terminal map[int]int, targets []Target) *Target {
	if pid <= 0 || len(terminal) == 0 {
		return nil
	}
	seen := map[int]bool{}
	for cur := pid; cur > 0 && !seen[cur] && len(seen) < 64; {
		seen[cur] = true
		if idx, ok := terminal[cur]; ok && idx >= 0 && idx < len(targets) {
			t := targets[idx]
			return &t
		}
		p, ok := procs[cur]
		if !ok || p.PPID == cur {
			break
		}
		cur = p.PPID
	}
	return nil
}

// sessionTargetFor is the task whose terminal session a process carries.
func sessionTargetFor(session string, targets []Target) *Target {
	if session == "" {
		return nil
	}
	for i := range targets {
		if targets[i].TaskID == session {
			t := targets[i]
			return &t
		}
	}
	return nil
}

func ownerFor(t Target, confidence Confidence) *Owner {
	workspaceName := t.WorkspaceName
	displayName := t.DisplayName
	if workspaceName == "" {
		workspaceName = displayName
	}
	if t.TaskID != "" {
		if t.TaskName != "" {
			displayName = t.TaskName
		} else if displayName == "" {
			displayName = workspaceName
		}
	} else if workspaceName != "" {
		displayName = workspaceName
	}
	return &Owner{
		WorkspaceID:   t.WorkspaceID,
		WorkspaceName: workspaceName,
		TaskID:        t.TaskID,
		TaskName:      t.TaskName,
		DisplayName:   displayName,
		Path:          t.Path,
		Confidence:    confidence,
	}
}

// Attribute assigns raw listeners to the targets they belong to and sorts
// them like Orca does: workspace ports first, then containers, then the
// rest, by port number and host.
func Attribute(raw []RawPort, procs map[int]Process, targets []Target) []Port {
	normalized, terminal := normalizeTargets(targets)
	ports := make([]Port, 0, len(raw))
	for _, r := range raw {
		info := procs[r.PID]
		name := firstNonEmpty(r.ProcessName, info.Name)
		command := firstNonEmpty(r.CommandLine, info.CommandLine)
		cwd := firstNonEmpty(r.Cwd, info.Cwd)

		p := Port{
			ID:          PortID(r.Host, r.Port, r.PID),
			BindHost:    r.Host,
			ConnectHost: ConnectHostForBindHost(r.Host),
			Port:        r.Port,
			PID:         r.PID,
			ProcessName: name,
			CommandLine: command,
			Protocol:    InferProtocol(r.Port),
		}

		chain := terminalTargetFor(r.PID, procs, terminal, targets)
		if chain == nil {
			chain = sessionTargetFor(r.Session, targets)
		}
		var chosen *Target
		var confidence Confidence

		if cwd != "" {
			if match := matchCwd(normalized, cwd); match != nil {
				t := match.target
				if chain != nil && chain.WorkspaceID == t.WorkspaceID && chain.TaskID != "" && t.TaskID == "" {
					t = *chain
				}
				chosen, confidence = &t, ConfidenceCwd
			}
		}
		if chosen == nil && command != "" {
			if match := matchCommand(normalized, command); match != nil {
				t := match.target
				if chain != nil && chain.WorkspaceID == t.WorkspaceID && chain.TaskID != "" && t.TaskID == "" {
					t = *chain
				}
				chosen, confidence = &t, ConfidenceCommand
			}
		}
		if chosen == nil && chain != nil {
			t := *chain
			chosen, confidence = &t, ConfidenceProcess
		}

		if chosen != nil && chosen.WorkspaceID != "" {
			p.Kind = KindWorkspace
			p.Owner = ownerFor(*chosen, confidence)
		} else if isContainerProcess(name, command) {
			p.Kind = KindContainer
		} else {
			p.Kind = KindExternal
		}
		ports = append(ports, p)
	}

	sortPorts(ports)
	return ports
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// IsContainerProcess reports whether a process looks like a container
// runtime or container backend.
func IsContainerProcess(processName, commandLine string) bool {
	return isContainerProcess(processName, commandLine)
}

func isContainerProcess(processName, commandLine string) bool {
	haystack := strings.ToLower(processName + " " + commandLine)
	return containerProcessPattern.MatchString(haystack)
}

// ComparePorts orders workspace ports before containers and the rest.
func ComparePorts(a, b Port) int {
	rank := func(k Kind) int {
		switch k {
		case KindWorkspace:
			return 0
		case KindContainer:
			return 1
		default:
			return 2
		}
	}
	if d := rank(a.Kind) - rank(b.Kind); d != 0 {
		return d
	}
	if a.Port != b.Port {
		return a.Port - b.Port
	}
	return strings.Compare(a.ConnectHost, b.ConnectHost)
}

func sortPorts(ps []Port) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && ComparePorts(ps[j], ps[j-1]) < 0; j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}
