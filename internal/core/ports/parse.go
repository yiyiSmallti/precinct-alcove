package ports

import (
	"encoding/csv"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var netstatListenerForeign = map[string]bool{
	"0.0.0.0:0": true,
	"[::]:0":    true,
}

// ParseAddressWithPort reads "127.0.0.1:3000", "*:3000", "[::1]:3000" and
// similar addresses, with an optional trailing "(LISTEN)" that some tools
// print.
func ParseAddressWithPort(value string) (host string, port int, ok bool) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) >= len(" (LISTEN)") && strings.EqualFold(trimmed[len(trimmed)-len(" (LISTEN)"):], " (LISTEN)") {
		trimmed = strings.TrimSpace(trimmed[:len(trimmed)-len(" (LISTEN)")])
	}
	if strings.HasPrefix(trimmed, "[") {
		if end := strings.Index(trimmed, "]:"); end > 1 {
			portText := trimmed[end+2:]
			if n, err := strconv.Atoi(portText); err == nil && n > 0 && n <= 65535 {
				return trimmed[1:end], n, true
			}
		}
	}
	colon := strings.LastIndex(trimmed, ":")
	if colon <= 0 || colon == len(trimmed)-1 {
		return "", 0, false
	}
	portText := trimmed[colon+1:]
	if strings.Trim(portText, "0123456789") != "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(portText)
	if err != nil || n <= 0 || n > 65535 {
		return "", 0, false
	}
	return trimmed[:colon], n, true
}

// ParseProcAddress decodes the kernel's hexadecimal ADDR:PORT form from
// /proc/net/tcp{,6}.
func ParseProcAddress(hexAddress string) (host string, port int, ok bool) {
	address, portText, found := strings.Cut(hexAddress, ":")
	if !found {
		return "", 0, false
	}
	portValue, err := strconv.ParseUint(portText, 16, 32)
	if err != nil || portValue == 0 || portValue > 65535 {
		return "", 0, false
	}
	port = int(portValue)
	switch len(address) {
	case 8:
		bytes := make([]string, 0, 4)
		for _, index := range []int{6, 4, 2, 0} {
			value, err := strconv.ParseUint(address[index:index+2], 16, 8)
			if err != nil {
				return "", 0, false
			}
			bytes = append(bytes, strconv.FormatUint(value, 10))
		}
		return strings.Join(bytes, "."), port, true
	case 32:
		upper := strings.ToUpper(address)
		if upper == strings.Repeat("0", 32) {
			return "::", port, true
		}
		if upper == "00000000000000000000000001000000" {
			return "::1", port, true
		}
		groups := make([]string, 0, 8)
		for i := 0; i < 32; i += 8 {
			chunk := strings.ToUpper(address[i : i+8])
			reversed := chunk[6:8] + chunk[4:6] + chunk[2:4] + chunk[0:2]
			for _, part := range []string{reversed[:4], reversed[4:]} {
				part = strings.TrimLeft(part, "0")
				if part == "" {
					part = "0"
				}
				groups = append(groups, strings.ToLower(part))
			}
		}
		return strings.Join(groups, ":"), port, true
	}
	return "", 0, false
}

// ParseProcNetTcpEndpoint decodes one endpoint of /proc/net/tcp or tcp6,
// folding IPv4-mapped IPv6 addresses back to dotted IPv4.
func ParseProcNetTcpEndpoint(hexAddress string) (host string, port int, ok bool) {
	address, portText, found := strings.Cut(hexAddress, ":")
	if !found {
		return "", 0, false
	}
	if len(address) == 32 && strings.EqualFold(address[:24], "0000000000000000FFFF0000") {
		return ParseProcAddress(address[24:] + ":" + portText)
	}
	return ParseProcAddress(hexAddress)
}

// ConnectHostForBindHost already normalizes wildcard binds for dedupe.
func DedupeRawPorts(raw []RawPort) []RawPort {
	seen := make(map[string]bool, len(raw))
	result := make([]RawPort, 0, len(raw))
	for _, p := range raw {
		key := ConnectHostForBindHost(p.Host) + ":" + strconv.Itoa(p.Port) + ":" + pidPart(p.PID)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, p)
	}
	return result
}

// ParseLsofListeningOutput reads `lsof -F pcnd` for TCP listeners: a p line
// starts a process, c names it, f starts a file record, d carries a socket
// identity, n carries an address.
func ParseLsofListeningOutput(output string) []RawPort {
	var result []RawPort
	pid := 0
	processName := ""
	socketID := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		tag := line[0]
		value := line[1:]
		switch tag {
		case 'p':
			if n, err := strconv.Atoi(value); err == nil {
				pid = n
			} else {
				pid = 0
			}
			processName = ""
			socketID = ""
		case 'c':
			processName = value
		case 'f':
			socketID = ""
		case 'd':
			socketID = value
		case 'n':
			host, port, ok := ParseAddressWithPort(value)
			if !ok {
				continue
			}
			result = append(result, RawPort{Host: host, Port: port, PID: pid, ProcessName: processName, SocketID: socketID})
		}
	}
	return DedupeRawPorts(result)
}

// ParseNetstatListeningOutput reads Windows `netstat -ano` output. Only TCP
// rows whose foreign address is a wildcard ":0" are listeners; IPv6 rows
// duplicating an IPv4 listener of the same process and port are dropped.
func ParseNetstatListeningOutput(output string) []RawPort {
	var all []RawPort
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.Contains(line, ":0 ") && !strings.HasSuffix(line, ":0") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.EqualFold(fields[0], "TCP") || !netstatListenerForeign[fields[2]] {
			continue
		}
		host, port, ok := ParseAddressWithPort(fields[1])
		if !ok {
			continue
		}
		pid, _ := strconv.Atoi(fields[len(fields)-1])
		all = append(all, RawPort{Host: host, Port: port, PID: pid})
	}
	ipv4 := map[string]bool{}
	for _, p := range all {
		if !strings.Contains(p.Host, ":") {
			ipv4[pidPart(p.PID)+":"+strconv.Itoa(p.Port)] = true
		}
	}
	filtered := make([]RawPort, 0, len(all))
	for _, p := range all {
		if strings.Contains(p.Host, ":") && ipv4[pidPart(p.PID)+":"+strconv.Itoa(p.Port)] {
			continue
		}
		filtered = append(filtered, p)
	}
	return DedupeRawPorts(filtered)
}

// ParseDarwinNetstatListeners reads the macOS `netstat -aln -p tcp` fallback.
func ParseDarwinNetstatListeners(output string) []RawPort {
	var result []RawPort
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimRight(line, "\r"))
		if len(fields) < 6 {
			continue
		}
		proto := strings.ToLower(fields[0])
		if proto != "tcp4" && proto != "tcp6" && proto != "tcp46" {
			continue
		}
		if fields[5] != "LISTEN" {
			continue
		}
		host, port, ok := parseDarwinNetstatEndpoint(fields[3])
		if ok {
			result = append(result, RawPort{Host: host, Port: port})
		}
	}
	return DedupeRawPorts(result)
}

func parseDarwinNetstatEndpoint(text string) (host string, port int, ok bool) {
	dot := strings.LastIndex(text, ".")
	if dot < 1 {
		return "", 0, false
	}
	host = text[:dot]
	portText := text[dot+1:]
	if strings.Trim(portText, "0123456789") != "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(portText)
	if err != nil || n <= 0 || n > 65535 {
		return "", 0, false
	}
	if host != "*" && !looksLikeIP(host) {
		return "", 0, false
	}
	// Long-mode netstat truncates scoped IPv6 text at 39 characters.
	if strings.Contains(host, "%") && len(host) == 39 {
		return "", 0, false
	}
	return host, n, true
}

func looksLikeIP(host string) bool {
	if strings.Contains(host, ":") {
		return regexp.MustCompile(`^[0-9A-Fa-f:.%]+$`).MatchString(host)
	}
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return false
		}
		if n, _ := strconv.Atoi(part); n > 255 {
			return false
		}
	}
	return true
}

// ParseLsofCwdOutput reads `lsof -a -p ... -d cwd -Fn`: p lines name the
// process and n lines its working directory.
func ParseLsofCwdOutput(output string) map[int]string {
	result := map[int]string{}
	pid := 0
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "p") {
			n, err := strconv.Atoi(line[1:])
			if err == nil {
				pid = n
			} else {
				pid = 0
			}
		} else if strings.HasPrefix(line, "n") && pid > 0 {
			result[pid] = UnescapeLsofName(line[1:])
		}
	}
	return result
}

// ParsePsTable reads `ps -axo pid=,ppid=,command=` or `-p ... -o
// pid=,ppid=,command=` output into processes by pid.
func ParsePsTable(output string) map[int]Process {
	result := map[int]Process{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimLeft(line, " \t")
		if line == "" {
			continue
		}
		pidText, rest := cutField(line)
		ppidText, command := cutField(rest)
		pid, err1 := strconv.Atoi(pidText)
		ppid, err2 := strconv.Atoi(ppidText)
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		command = strings.TrimSpace(command)
		name := ""
		if command != "" {
			first, _ := cutField(command)
			name = filepath.Base(strings.Trim(first, `"'`))
		}
		result[pid] = Process{PID: pid, PPID: ppid, Name: name, CommandLine: command}
	}
	return result
}

func cutField(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", ""
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeft(s[i:], " \t")
}

type windowsProcessJSON struct {
	ProcessID       int    `json:"ProcessId"`
	ParentProcessID int    `json:"ParentProcessId"`
	Name            string `json:"Name"`
	CommandLine     string `json:"CommandLine"`
}

// ParseWindowsProcessJSON reads the JSON array PowerShell prints for
// Win32_Process.
func ParseWindowsProcessJSON(output string) (map[int]Process, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return map[int]Process{}, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		trimmed = "[" + trimmed + "]"
	}
	var rows []windowsProcessJSON
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, err
	}
	result := make(map[int]Process, len(rows))
	for _, row := range rows {
		if row.ProcessID <= 0 {
			continue
		}
		result[row.ProcessID] = Process{
			PID:         row.ProcessID,
			PPID:        row.ParentProcessID,
			Name:        row.Name,
			CommandLine: row.CommandLine,
		}
	}
	return result, nil
}

// ParseTasklistCSV reads `tasklist /FO CSV /NH`: name, pid, session, ...
func ParseTasklistCSV(output string) map[int]Process {
	result := map[int]Process{}
	reader := csv.NewReader(strings.NewReader(output))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	for {
		row, err := reader.Read()
		if err != nil {
			break
		}
		if len(row) < 2 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(row[1]))
		if err != nil || pid <= 0 {
			continue
		}
		result[pid] = Process{PID: pid, Name: strings.TrimSpace(row[0])}
	}
	return result
}

type procNetRow struct {
	LocalAddress string
	State        string
	UID          int
	Inode        uint64
}

func parseProcNetTcpRows(content string) []procNetRow {
	var rows []procNetRow
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(strings.TrimRight(line, "\r"))
		if len(fields) < 10 {
			continue
		}
		uid, err1 := strconv.Atoi(fields[7])
		inode, err2 := strconv.ParseUint(fields[9], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rows = append(rows, procNetRow{LocalAddress: fields[1], State: fields[3], UID: uid, Inode: inode})
	}
	return rows
}

// ProcNetListener is one listening socket from /proc/net/tcp{,6}.
type ProcNetListener struct {
	Host  string
	Port  int
	Inode uint64
}

// ParseProcNetTcp keeps listeners of this user and of system services; other
// login users' listeners are hidden the way non-root lsof hides them on
// macOS. ownUID must be -1 when the uid is unknown.
func ParseProcNetTcp(content string, ownUID int) []ProcNetListener {
	var result []ProcNetListener
	for _, row := range parseProcNetTcpRows(content) {
		if !strings.EqualFold(row.State, "0A") || row.Inode == 0 {
			continue
		}
		if isAnotherLoginUsersListener(row.UID, ownUID) {
			continue
		}
		host, port, ok := ParseProcNetTcpEndpoint(row.LocalAddress)
		if !ok {
			continue
		}
		result = append(result, ProcNetListener{Host: host, Port: port, Inode: row.Inode})
	}
	return result
}

func isAnotherLoginUsersListener(uid, ownUID int) bool {
	if ownUID < 0 || ownUID == 0 || uid == ownUID {
		return false
	}
	isServiceAccount := uid < 1000 || uid == 65534 || (uid >= 61184 && uid <= 65519)
	return !isServiceAccount
}

// ParseProcStatPPID reads the parent pid from /proc/<pid>/stat, taking care
// of a process name that itself contains spaces or parentheses.
func ParseProcStatPPID(stat string) (int, bool) {
	closeParen := strings.LastIndex(stat, ")")
	if closeParen < 0 {
		return 0, false
	}
	rest := strings.TrimSpace(stat[closeParen+1:])
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

// UnescapeLsofName undoes lsof's escaping of names: \\, \b, \f, \n, \r, \t
// and runs of \xNN bytes.
func UnescapeLsofName(name string) string {
	if !strings.Contains(name, `\`) {
		return name
	}
	var out []byte
	for i := 0; i < len(name); {
		if name[i] != '\\' || i+1 >= len(name) {
			out = append(out, name[i])
			i++
			continue
		}
		next := name[i+1]
		switch next {
		case '\\':
			out = append(out, '\\')
			i += 2
		case 'b':
			out = append(out, '\b')
			i += 2
		case 'f':
			out = append(out, '\f')
			i += 2
		case 'n':
			out = append(out, '\n')
			i += 2
		case 'r':
			out = append(out, '\r')
			i += 2
		case 't':
			out = append(out, '\t')
			i += 2
		case 'x':
			start := i
			for i+3 < len(name) && name[i] == '\\' && name[i+1] == 'x' {
				v, err := strconv.ParseUint(name[i+2:i+4], 16, 8)
				if err != nil {
					break
				}
				out = append(out, byte(v))
				i += 4
			}
			if i == start {
				out = append(out, name[i])
				i++
			}
		default:
			out = append(out, name[i])
			i++
		}
	}
	if !utf8.Valid(out) {
		return name
	}
	return string(out)
}
