package mesh

// MethodTerminalPorts is what the resident host's terminals tell about the
// ports their programs listen on, for the port panel of the windows attached
// to it: the window scans this computer, the host has the terminals.
const MethodTerminalPorts = "remote.terminal.ports"

// TerminalPorts answers MethodTerminalPorts. Seqs count within Epoch: a
// restarted host counts afresh.
type TerminalPorts struct {
	Epoch     string             `json:"epoch"`
	HostPID   int                `json:"hostPid"`
	Terminals []TerminalPortInfo `json:"terminals"`
}

// TerminalPortInfo is one running terminal session: its program's process,
// 0 when the platform does not tell it, and the addresses it printed. Run
// names this start of the session.
type TerminalPortInfo struct {
	WorkspaceID string        `json:"workspaceId"`
	SessionID   string        `json:"sessionId"`
	Run         int64         `json:"run"`
	PID         int           `json:"pid,omitempty"`
	URLs        []TerminalURL `json:"urls,omitempty"`
}

// TerminalURL is an address (scheme, host and port) a terminal printed. Seq
// grows each time it is printed.
type TerminalURL struct {
	Seq int64  `json:"seq"`
	URL string `json:"url"`
}
