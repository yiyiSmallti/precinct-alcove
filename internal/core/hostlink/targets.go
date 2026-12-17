// Package hostlink connects the desktop to a resident host through a system
// transport. Only names are imported. OpenSSH owns authentication and routing.
package hostlink

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type Target struct {
	Kind string
	Name string
}

func (t Target) ID() string    { return t.Kind + ":" + t.Name }
func (t Target) Label() string { return strings.ToUpper(t.Kind) + " · " + t.Name }

var alias = regexp.MustCompile(`^[\pL\pN_][\pL\pN_.-]*$`)

func (t Target) valid() bool {
	switch t.Kind {
	case "ssh":
		return alias.MatchString(t.Name)
	case "wsl":
		return t.Name != "" && !strings.HasPrefix(t.Name, "-") && !strings.ContainsAny(t.Name, "\x00\r\n/\\") && !strings.HasPrefix(strings.ToLower(t.Name), "docker-desktop")
	}
	return false
}

// Support quotes and escapes on Host and Include lines without running Match
// exec, expanding shell variables or evaluating command substitutions.
func fields(line string) []string {
	var words []string
	var b strings.Builder
	quoted, escape := false, false
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for _, r := range line {
		switch {
		case escape:
			if !strings.ContainsRune(" \t\\\"#", r) {
				b.WriteRune('\\')
			}
			b.WriteRune(r)
			escape = false
		case r == '\\':
			escape = true
		case r == '"':
			quoted = !quoted
		case !quoted && r == '#':
			flush()
			return words
		case !quoted && (r == ' ' || r == '\t' || r == '='):
			flush()
		default:
			b.WriteRune(r)
		}
	}
	if quoted || escape {
		return nil
	}
	flush()
	return words
}

func SSHConfig(home string) ([]Target, error) {
	dir := filepath.Join(home, ".ssh")
	seen := map[string]bool{}
	aliases := map[string]bool{}
	var out []Target
	var visit func(string, int) error
	visit = func(path string, depth int) error {
		if seen[path] || depth > 16 || len(seen) >= 512 {
			return nil
		}
		seen[path] = true
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("SSH 配置不是普通文件")
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			words := fields(scanner.Text())
			if len(words) < 2 {
				continue
			}
			for _, word := range words[1:] {
				switch strings.ToLower(words[0]) {
				case "host":
					t := Target{"ssh", word}
					if t.valid() && !aliases[strings.ToLower(word)] {
						aliases[strings.ToLower(word)] = true
						out = append(out, t)
					}
				case "include":
					if strings.HasPrefix(word, "~/") {
						word = filepath.Join(home, word[2:])
					} else if !filepath.IsAbs(word) {
						word = filepath.Join(dir, word)
					}
					matches, err := filepath.Glob(word)
					if err != nil {
						return err
					}
					for _, match := range matches {
						if err := visit(match, depth+1); err != nil {
							return err
						}
					}
				}
			}
		}
		return scanner.Err()
	}
	err := visit(filepath.Join(dir, "config"), 0)
	return out, err
}

// WSL lists the distributions; running keeps only those already started,
// which connecting to does not wake.
func WSL(ctx context.Context, running bool) ([]Target, error) {
	args := []string{"--list", "--quiet"}
	if running {
		args = append(args, "--running")
	}
	b, err := wslCommand(ctx, args...).Output()
	if err != nil {
		return nil, err
	}
	return distros(b), nil
}

func wslCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, wslBinary(), args...)
	hideWindow(cmd)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	// A deleted working directory must not look like a missing WSL.
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

// decode reads wsl.exe's own output, UTF-16LE unless WSL_UTF8 is honoured.
func decode(b []byte) string {
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.IndexByte(b, 0) >= 0 {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}

func distros(b []byte) []Target {
	var out []Target
	for line := range strings.SplitSeq(strings.TrimPrefix(decode(b), "\ufeff"), "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		t := Target{"wsl", name}
		if t.valid() && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// Forward is one port forward: Remote listens on the host and leads here,
// else the port is on this computer and leads to what the host sees.
type Forward struct {
	Remote bool
	Listen string
	Dest   string // host:port
}

func (f Forward) String() string {
	dir := "L"
	if f.Remote {
		dir = "R"
	}
	return dir + ":" + f.Listen + ":" + f.Dest
}

// JoinForwards is the spec of a list of forwards, as ParseForwards reads it.
func JoinForwards(list []Forward) string {
	var out []string
	for _, f := range list {
		out = append(out, f.String())
	}
	return strings.Join(out, ", ")
}

// ParseForwards reads comma or whitespace separated L:listen:host:port and
// R:listen:host:port.
func ParseForwards(spec string) ([]Forward, error) {
	var list []Forward
	seen := map[string]bool{}
	for _, item := range strings.Fields(strings.ReplaceAll(spec, ",", " ")) {
		dir, rest, _ := strings.Cut(item, ":")
		port, dest, _ := strings.Cut(rest, ":")
		host, to, err := net.SplitHostPort(dest)
		if err != nil || dir != "L" && dir != "R" || (!alias.MatchString(host) && net.ParseIP(host) == nil) {
			return nil, fmt.Errorf("无效的转发规则 %q", item)
		}
		for _, p := range []string{port, to} {
			n, e := strconv.ParseUint(p, 10, 16)
			if e != nil || n == 0 || strconv.Itoa(int(n)) != p {
				return nil, fmt.Errorf("无效的端口 %q", p)
			}
		}
		if seen[dir+port] {
			return nil, fmt.Errorf("重复监听端口 %s", port)
		}
		seen[dir+port] = true
		list = append(list, Forward{Remote: dir == "R", Listen: port, Dest: net.JoinHostPort(host, to)})
	}
	return list, nil
}

// forwardArgs never opens a wildcard listener.
func forwardArgs(spec string) ([]string, error) {
	list, err := ParseForwards(spec)
	if err != nil {
		return nil, err
	}
	var args []string
	for _, f := range list {
		dir := "-L"
		if f.Remote {
			dir = "-R"
		}
		args = append(args, dir, "127.0.0.1:"+f.Listen+":"+f.Dest)
	}
	return args, nil
}

// Store only the user's selections. Unknown keys (including other hosts) are
// round-tripped verbatim and each write leaves a backup.
type Store string

func (s Store) Load(t Target) (string, error) {
	var doc map[string]json.RawMessage
	if err := fsutil.ReadJSON(string(s), &doc); err != nil {
		return "", err
	}
	var spec string
	if b, ok := doc[t.ID()]; ok {
		err := json.Unmarshal(b, &spec)
		return spec, err
	}
	return "", nil
}

func (s Store) Save(t Target, spec string) error {
	if !t.valid() || t.Kind != "ssh" {
		return errors.New("请选择 SSH 主机")
	}
	if _, err := forwardArgs(spec); err != nil {
		return err
	}
	return s.edit(func(doc map[string]json.RawMessage) { doc[t.ID()], _ = json.Marshal(spec) })
}

// connectedKey lists the hosts to connect again at the next start: those the
// user connected and has not disconnected. No target has a name without ":".
const connectedKey = "connected"

func (s Store) Connected() ([]Target, error) {
	var doc map[string]json.RawMessage
	if err := fsutil.ReadJSON(string(s), &doc); err != nil {
		return nil, err
	}
	return connected(doc), nil
}

func connected(doc map[string]json.RawMessage) []Target {
	var ids []string
	if json.Unmarshal(doc[connectedKey], &ids) != nil {
		return nil
	}
	var out []Target
	for _, id := range ids {
		kind, name, _ := strings.Cut(id, ":")
		if t := (Target{kind, name}); t.valid() && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func (s Store) SetConnected(t Target, on bool) error {
	if list, err := s.Connected(); err == nil && slices.Contains(list, t) == on {
		return nil
	}
	return s.edit(func(doc map[string]json.RawMessage) {
		ids := []string{}
		for _, other := range connected(doc) {
			if other != t {
				ids = append(ids, other.ID())
			}
		}
		if on {
			ids = append(ids, t.ID())
		}
		doc[connectedKey], _ = json.Marshal(ids)
	})
}

func (s Store) edit(change func(map[string]json.RawMessage)) error {
	doc := map[string]json.RawMessage{}
	path := string(s)
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &doc); err != nil || doc == nil {
			return fmt.Errorf("无法读取主机配置 %s", path)
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	change(doc)
	return fsutil.WriteJSON(path, doc, 0600)
}
