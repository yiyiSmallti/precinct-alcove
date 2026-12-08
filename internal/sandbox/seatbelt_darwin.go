package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const sandboxExec = "/usr/bin/sandbox-exec"

func platformKind() string {
	if _, err := os.Stat(sandboxExec); err != nil {
		return "none"
	}
	return "seatbelt"
}

func newPlatform(Config) (platform, error) {
	if platformKind() != "seatbelt" {
		return nil, errors.New("这台设备没有 sandbox-exec，不能开 bot 沙盒")
	}
	return &seatbelt{}, nil
}

// seatbelt generates one profile per sandbox and starts every command
// through sandbox-exec; children inherit the profile.
type seatbelt struct{ profile string }

func (*seatbelt) kind() string        { return "seatbelt" }
func (*seatbelt) proxyOverUnix() bool { return false }
func (*seatbelt) path() string {
	return "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin"
}

// systemRead are the system locations a sandbox may read. The owner's home,
// other users, external volumes, the Alcove data directory and keychains
// are not among them.
var systemRead = []string{
	"/System", "/usr", "/bin", "/sbin", "/Library", "/opt/homebrew", "/usr/local",
	"/private/etc", "/private/var/db/timezone", "/private/var/db/dyld", "/private/var/select",
	"/Applications/Xcode.app", "/dev",
}

// systemDeny overrides systemRead.
var systemDeny = []string{"/Library/Keychains", "/Library/Application Support"}

func (sb *seatbelt) prepare(s *Sandbox, runDir string) error {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("(version 1)")
	w("(deny default)")
	w("(allow process-exec process-fork)")
	w("(allow signal (target same-sandbox))")
	w("(allow process-info* (target same-sandbox))")
	w("(allow sysctl-read)")
	w("(allow ipc-posix-sem)")
	w("(allow pseudo-tty)")
	w("(allow user-preference-read)")
	w("(allow ipc-posix-shm-read* (ipc-posix-name-prefix \"apple.cfprefs.\"))")
	// Lookups for user info, preferences and certificate trust; not the
	// keychain (com.apple.SecurityServer) and not the window server.
	w("(allow mach-lookup (global-name \"com.apple.system.opendirectoryd.libinfo\") (global-name \"com.apple.cfprefsd.daemon\") (global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\") (global-name \"com.apple.trustd.agent\") (global-name \"com.apple.system.notification_center\") (global-name \"com.apple.logd\") (global-name \"com.apple.diagnosticd\"))")
	// stat() anywhere: path resolution needs the parents' metadata. Listing
	// or reading a directory or file still needs file-read-data below.
	w("(allow file-read-metadata)")
	w("(allow file-read* (literal \"/private/var/db/xcode_select_link\") (literal \"/\") (literal \"/etc\") (literal \"/var\") (literal \"/tmp\") (literal \"/private\") (literal \"/private/var\"))")
	read := developerDirs()
	for _, p := range systemRead {
		if exists(p) {
			read = append(read, canonical(p))
		}
	}
	w("(allow file-read* %s)", subpaths(read))
	w("(allow file-read* file-write* (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/tty\") (literal \"/dev/ptmx\") (regex #\"^/dev/ttys[0-9]+$\") (regex #\"^/dev/fd/\"))")
	if len(s.readable) > 0 {
		w("(allow file-read* %s)", subpaths(s.readable))
	}
	w("(allow file-read* file-write* %s)", subpaths(s.writable))
	if len(s.wfiles) > 0 {
		var lits []string
		for _, f := range s.wfiles {
			lits = append(lits, "(literal "+quote(f)+")")
		}
		w("(allow file-read* file-write* %s)", strings.Join(lits, " "))
	}
	// Last, so no allow above can reopen them.
	w("(deny file-read* file-write* %s)", subpaths(systemDeny))
	// No direct network: only the host proxy's loopback port.
	w("(allow system-socket)")
	w("(allow network-outbound (remote ip \"localhost:%d\"))", s.proxy.port())
	sb.profile = filepath.Join(runDir, "profile.sb")
	return os.WriteFile(sb.profile, []byte(b.String()), 0o600)
}

func (sb *seatbelt) command(s *Sandbox, argv []string, cwd string, env []string) (*exec.Cmd, func(), error) {
	args := append([]string{"-f", sb.profile, "--"}, argv...)
	cmd := exec.Command(sandboxExec, args...)
	cmd.Dir = cwd
	// sandbox-exec is a platform binary: the loader ignores DYLD_* for it,
	// and Exec refuses them for what runs inside.
	cmd.Env = env
	return cmd, func() {}, nil
}

// developerDirs is the active Xcode or Command Line Tools, wherever it is
// installed: /usr/bin/git and friends are xcrun shims that load from it.
func developerDirs() []string {
	out, err := exec.Command("/usr/bin/xcode-select", "-p").Output()
	if err != nil {
		return nil
	}
	dir := canonical(strings.TrimSpace(string(out)))
	if i := strings.Index(dir, ".app/"); i >= 0 {
		dir = dir[:i+len(".app")]
	}
	if dir == "" || dir == "/" {
		return nil
	}
	return []string{dir}
}

func subpaths(ps []string) string {
	var out []string
	for _, p := range ps {
		out = append(out, "(subpath "+quote(p)+")")
	}
	return strings.Join(out, " ")
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
