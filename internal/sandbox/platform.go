package sandbox

import "os/exec"

// platform is the system sandbox of one OS.
type platform interface {
	kind() string
	// proxyOverUnix: the sandbox has its own network namespace and reaches
	// the host proxy through a Unix socket.
	proxyOverUnix() bool
	// path is PATH inside the sandbox.
	path() string
	// prepare runs once in Open, after the proxy started.
	prepare(s *Sandbox, runDir string) error
	// command wraps argv; the cleanup runs after the command ended.
	command(s *Sandbox, argv []string, cwd string, env []string) (*exec.Cmd, func(), error)
}
