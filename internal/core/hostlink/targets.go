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

func WSL(ctx context.Context) ([]Target, error) {
	b, err := exec.CommandContext(ctx, "wsl.exe", "--list", "--quiet").Output()
	if err != nil {
		return nil, err
	}
	return distros(b), nil
}

func distros(b []byte) []Target {
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.IndexByte(b, 0) >= 0 {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		b = []byte(string(utf16.Decode(u)))
	}
	var out []Target
	for line := range strings.SplitSeq(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		t := Target{"wsl", name}
		if t.valid() && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// Forwards are comma or whitespace separated L:listen:destination:port and
// R:listen:destination:port. Never open a wildcard listener by default.
func forwardArgs(spec string) ([]string, error) {
	var args []string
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
		args = append(args, "-"+dir, "127.0.0.1:"+port+":"+net.JoinHostPort(host, to))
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
	doc := map[string]json.RawMessage{}
	path := string(s)
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &doc); err != nil || doc == nil {
			return fmt.Errorf("无法读取转发配置 %s", path)
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc[t.ID()], _ = json.Marshal(spec)
	return fsutil.WriteJSON(path, doc, 0600)
}
