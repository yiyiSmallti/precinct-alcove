package ports

import (
	"reflect"
	"testing"
)

func TestParseAddressWithPort(t *testing.T) {
	cases := []struct {
		in   string
		host string
		port int
		ok   bool
	}{
		{"127.0.0.1:3000", "127.0.0.1", 3000, true},
		{"*:8080", "*", 8080, true},
		{"[::1]:5173", "::1", 5173, true},
		{"[::]:443 (LISTEN)", "::", 443, true},
		{"localhost:80", "localhost", 80, true},
		{"127.0.0.1:0", "", 0, false},
		{"127.0.0.1:70000", "", 0, false},
		{"127.0.0.1", "", 0, false},
	}
	for _, tc := range cases {
		host, port, ok := ParseAddressWithPort(tc.in)
		if ok != tc.ok || host != tc.host || port != tc.port {
			t.Errorf("ParseAddressWithPort(%q) = (%q, %d, %v), want (%q, %d, %v)", tc.in, host, port, ok, tc.host, tc.port, tc.ok)
		}
	}
}

func TestParseProcAddress(t *testing.T) {
	cases := []struct {
		in   string
		host string
		port int
		ok   bool
	}{
		{"0100007F:0BB8", "127.0.0.1", 3000, true},
		{"00000000000000000000000001000000:1F90", "::1", 8080, true},
		{"00000000000000000000000000000000:0050", "::", 80, true},
		{"0000000000000000FFFF00000100007F:0BB8", "127.0.0.1", 3000, true},
		{"0100007F:0000", "", 0, false},
		{"bad", "", 0, false},
	}
	for _, tc := range cases {
		host, port, ok := ParseProcNetTcpEndpoint(tc.in)
		if ok != tc.ok || host != tc.host || port != tc.port {
			t.Errorf("ParseProcNetTcpEndpoint(%q) = (%q, %d, %v), want (%q, %d, %v)", tc.in, host, port, ok, tc.host, tc.port, tc.ok)
		}
	}
}

func TestParseLsofListeningOutput(t *testing.T) {
	output := "p120\ncnode\nf10\nd0x1\nn127.0.0.1:3000\nn[::1]:3000\np121\ncGo\nf11\nd0x2\nn*:8080\np120\ncnode\nf12\nd0x3\nn127.0.0.1:3000\n"
	raw := ParseLsofListeningOutput(output)
	if len(raw) != 3 {
		t.Fatalf("got %d listeners, want 3: %+v", len(raw), raw)
	}
	if raw[0].PID != 120 || raw[0].ProcessName != "node" || raw[0].Host != "127.0.0.1" || raw[0].Port != 3000 || raw[0].SocketID != "0x1" {
		t.Errorf("first listener = %+v", raw[0])
	}
	if raw[1].Host != "::1" || raw[1].Port != 3000 {
		t.Errorf("IPv6 listener = %+v", raw[1])
	}
	if raw[2].Host != "*" || raw[2].Port != 8080 || raw[2].ProcessName != "Go" {
		t.Errorf("wildcard listener = %+v", raw[2])
	}
}

func TestParseNetstatListeningOutput(t *testing.T) {
	output := "Active Connections\n\n" +
		"  Proto  Local Address          Foreign Address        State           PID\n" +
		"  TCP    0.0.0.0:135            0.0.0.0:0              LISTENING       1234\n" +
		"  TCP    127.0.0.1:3000         0.0.0.0:0              LISTENING       5678\n" +
		"  TCP    [::]:135               [::]:0                 LISTENING       1234\n" +
		"  TCP    [::1]:3000             [::]:0                 LISTENING       5678\n" +
		"  TCP    127.0.0.1:50000        127.0.0.1:3000         ESTABLISHED     5678\n" +
		"  TCP    [::]:445               [::]:0                 ABHÖREN         4\n"
	raw := ParseNetstatListeningOutput(output)
	if len(raw) != 3 {
		t.Fatalf("got %d listeners, want 3: %+v", len(raw), raw)
	}
	got := map[string]RawPort{}
	for _, p := range raw {
		got[p.Host+":"+itoa(p.Port)] = p
	}
	if p, ok := got["0.0.0.0:135"]; !ok || p.PID != 1234 {
		t.Errorf("missing IPv4 135: %+v", raw)
	}
	if p, ok := got["127.0.0.1:3000"]; !ok || p.PID != 5678 {
		t.Errorf("missing IPv4 3000: %+v", raw)
	}
	if p, ok := got[":::445"]; !ok || p.PID != 4 {
		t.Errorf("localized listener row lost: %+v", raw)
	}
}

func TestParseDarwinNetstatListeners(t *testing.T) {
	output := "Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)\n" +
		"tcp4       0      0  127.0.0.1.3000         *.*                    LISTEN\n" +
		"tcp46      0      0  *.8080                 *.*                    LISTEN\n" +
		"tcp6       0      0  ::1.9000               *.*                    LISTEN\n" +
		"tcp4       0      0  127.0.0.1.50000        127.0.0.1.3000         ESTABLISHED\n"
	raw := ParseDarwinNetstatListeners(output)
	want := []RawPort{
		{Host: "127.0.0.1", Port: 3000},
		{Host: "*", Port: 8080},
		{Host: "::1", Port: 9000},
	}
	if !reflect.DeepEqual(raw, want) {
		t.Fatalf("got %+v, want %+v", raw, want)
	}
}

func TestLsofMetadataParsers(t *testing.T) {
	cwds := ParseLsofCwdOutput("p123\nn/Users/dev/my\\x20project\np456\nn/tmp/work\n")
	if cwds[123] != "/Users/dev/my project" || cwds[456] != "/tmp/work" {
		t.Errorf("cwds = %+v", cwds)
	}
	if got := UnescapeLsofName(`/a\\b\nc\x41`); got != "/a\\b\ncA" {
		t.Errorf("UnescapeLsofName = %q", got)
	}
	procs := ParsePsTable("  100     1 /bin/zsh -l\n  200   100 node server.js\n")
	if procs[100].PPID != 1 || procs[100].CommandLine != "/bin/zsh -l" || procs[100].Name != "zsh" {
		t.Errorf("ps row 100 = %+v", procs[100])
	}
	if procs[200].PPID != 100 || procs[200].Name != "node" {
		t.Errorf("ps row 200 = %+v", procs[200])
	}
}

func TestWindowsProcessParsers(t *testing.T) {
	single := `{"ProcessId":42,"ParentProcessId":7,"Name":"node.exe","CommandLine":"node server.js"}`
	procs, err := ParseWindowsProcessJSON(single)
	if err != nil || procs[42].PPID != 7 || procs[42].Name != "node.exe" {
		t.Fatalf("single process = %+v, err %v", procs, err)
	}
	rows, err := ParseWindowsProcessJSON(`[{"ProcessId":1,"ParentProcessId":0,"Name":"a","CommandLine":null},{"ProcessId":2,"ParentProcessId":1,"Name":"b","CommandLine":"b.exe"}]`)
	if err != nil || len(rows) != 2 || rows[2].CommandLine != "b.exe" {
		t.Fatalf("rows = %+v, err %v", rows, err)
	}
	listed := ParseTasklistCSV("\"node.exe\",\"5678\",\"Console\",\"1\",\"50,000 K\"\r\n")
	if listed[5678].Name != "node.exe" {
		t.Errorf("tasklist = %+v", listed)
	}
}

func TestParseProcNetTcp(t *testing.T) {
	content := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000   501        0 12345 1 0000000000000000 100 0 0 10 0\n" +
		"   1: 00000000:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 12346 1 0000000000000000 100 0 0 10 0\n" +
		"   2: 0100007F:1F90 0100007F:0BB8 01 00000000:00000000 00:00000000 00000000   501        0 12347 1 0000000000000000 100 0 0 10 0\n" +
		"   3: 0100007F:2328 00000000:0000 0A 00000000:00000000 00:00000000 00000000   501        0 0 1 0000000000000000 100 0 0 10 0\n"
	listeners := ParseProcNetTcp(content, 501)
	if len(listeners) != 1 || listeners[0].Host != "127.0.0.1" || listeners[0].Port != 3000 || listeners[0].Inode != 12345 {
		t.Fatalf("listeners = %+v", listeners)
	}
	if ppid, ok := ParseProcStatPPID("123 (my (weird) app) S 45 1 1 0 -1 0 0 0"); !ok || ppid != 45 {
		t.Errorf("ppid = %d, %v", ppid, ok)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
