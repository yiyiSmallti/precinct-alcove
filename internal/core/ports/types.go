// Package ports finds the TCP ports listening on this computer, says which
// workspace and task a listener belongs to, and reads the web pages that
// printed URLs in a terminal serve.
//
// The behavior follows Orca's workspace port scanner: macOS reads lsof with
// netstat as its fallback, Windows reads netstat and its process table, and
// Linux reads /proc. Attribution prefers a process's working directory, then
// a workspace path in its command line; a listener descended from one of
// Alcove's terminal processes, or (on Windows) carrying its session in the
// environment, also belongs to that terminal's task.
package ports

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Kind says what a listener belongs to.
type Kind string

const (
	KindWorkspace Kind = "workspace"
	KindContainer Kind = "container"
	KindExternal  Kind = "external"
)

// Protocol is the scheme a port most likely speaks.
type Protocol string

const (
	ProtocolHTTP    Protocol = "http"
	ProtocolHTTPS   Protocol = "https"
	ProtocolUnknown Protocol = "unknown"
)

// Confidence is the evidence that tied a port to a workspace.
type Confidence string

const (
	ConfidenceCwd     Confidence = "cwd"
	ConfidenceCommand Confidence = "command"
	ConfidenceProcess Confidence = "process"
)

// Owner names the workspace and, when known, task that owns a listener.
type Owner struct {
	WorkspaceID   string     `json:"workspaceId"`
	WorkspaceName string     `json:"workspaceName,omitempty"`
	TaskID        string     `json:"taskId,omitempty"`
	TaskName      string     `json:"taskName,omitempty"`
	DisplayName   string     `json:"displayName"`
	Path          string     `json:"path,omitempty"`
	Confidence    Confidence `json:"confidence"`
}

// Port is one listening TCP socket.
type Port struct {
	ID            string   `json:"id"`
	BindHost      string   `json:"bindHost"`
	ConnectHost   string   `json:"connectHost"`
	Port          int      `json:"port"`
	PID           int      `json:"pid,omitempty"`
	ProcessName   string   `json:"processName,omitempty"`
	CommandLine   string   `json:"commandLine,omitempty"`
	Protocol      Protocol `json:"protocol"`
	Kind          Kind     `json:"kind"`
	Owner         *Owner   `json:"owner,omitempty"`
	AdvertisedURL string   `json:"advertisedUrl,omitempty"`
}

// Result is one scan of the local machine.
type Result struct {
	Platform          string    `json:"platform"`
	ScannedAt         time.Time `json:"scannedAt"`
	Ports             []Port    `json:"ports"`
	UnavailableReason string    `json:"unavailableReason,omitempty"`
}

// Target is a workspace or task a listener may belong to. A workspace is
// always offered by its base folder; a task with its own branch folder is
// offered with that folder, and every terminal process it runs is listed so
// a child process can be traced back to it.
type Target struct {
	WorkspaceID   string
	WorkspaceName string
	TaskID        string
	TaskName      string
	DisplayName   string
	Path          string
	TerminalPIDs  []int
}

// RawPort is a listener as the operating system reports it, before
// attribution.
type RawPort struct {
	Host        string
	Port        int
	PID         int
	ProcessName string
	CommandLine string
	Cwd         string
	// Session is the terminal session (a task's id) named in the process's
	// environment, where the platform's scan reads it (Windows, whose
	// terminals do not tell their process).
	Session  string
	SocketID string
}

// Process is what the operating system tells us about one process.
type Process struct {
	PID         int
	PPID        int
	Name        string
	CommandLine string
	Cwd         string
}

// ScanRequest asks for a scan of the local listeners against targets.
type ScanRequest struct {
	Targets         []Target
	Advertised      *URLWatcher
	RequireMetadata bool
	MaxPorts        int
}

// KillRequest asks to stop the process listening on a port.
type KillRequest struct {
	PID  int
	Port int
	// HostPID is the resident host a window is attached to, 0 for none: it
	// is Alcove too, and is not stopped.
	HostPID    int
	Targets    []Target
	Advertised *URLWatcher
}

// ConnectHostForBindHost turns a wildcard bind address into a local address
// a browser can connect to.
func ConnectHostForBindHost(host string) string {
	switch host {
	case "*", "0.0.0.0", "::":
		return "localhost"
	}
	return host
}

// HostForURL brackets an IPv6 literal for a URL authority.
func HostForURL(host string) string {
	if host == "" {
		return "localhost"
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]"
	}
	return host
}

// AddressForPort is the authority shown and copied for a port: an
// advertised host when a workspace terminal printed one, else the connect
// address and port.
func AddressForPort(p Port) string {
	fallback := HostForURL(p.ConnectHost) + ":" + strconv.Itoa(p.Port)
	if p.Kind == KindWorkspace && p.AdvertisedURL != "" {
		if u, err := url.Parse(p.AdvertisedURL); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return fallback
}

// BrowserURL is the URL the browser actions open.
func BrowserURL(p Port) string {
	if p.Kind == KindWorkspace && p.AdvertisedURL != "" {
		return p.AdvertisedURL
	}
	scheme := "http"
	if p.Protocol == ProtocolHTTPS {
		scheme = "https"
	}
	return scheme + "://" + HostForURL(p.ConnectHost) + ":" + strconv.Itoa(p.Port)
}

// PortID is the stable id of a raw listener.
func PortID(host string, port, pid int) string {
	return host + ":" + strconv.Itoa(port) + ":" + pidPart(pid)
}

func pidPart(pid int) string {
	if pid <= 0 {
		return "unknown"
	}
	return strconv.Itoa(pid)
}
