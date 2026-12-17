package hostlink

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestImportHosts(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(dir, "hosts d"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		"config":           "Host dev DEV !skip *.example db? -o\n  ProxyJump gateway\nInclude \"hosts d/*.conf\"\n",
		"hosts d/one.conf": "Include config\nHOST=builder db # comment\nMatch all\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SSHConfig(home)
	if err != nil || !slices.Equal(got, []Target{{"ssh", "dev"}, {"ssh", "builder"}, {"ssh", "db"}}) {
		t.Fatal(got, err)
	}
	b := []byte{}
	for _, u := range utf16.Encode([]rune("\ufeff* Ubuntu\r\nDocker-Desktop-data\r\n开发环境\r\n")) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	if got := distros(b); !slices.Equal(got, []Target{{"wsl", "Ubuntu"}, {"wsl", "开发环境"}}) {
		t.Fatal(got)
	}
}
func TestForwardRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ports.json")
	store := Store(path)
	target := Target{"ssh", "dev"}
	const spec = "L:8080:localhost:80, R:9090:[::1]:9000"
	const old = `{"future":{"version":2}}`
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(target, spec); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Load(target); err != nil || got != spec {
		t.Fatal(got, err)
	}
	b, _ := os.ReadFile(path + ".bak")
	if string(b) != old {
		t.Fatal("backup")
	}
	b, _ = os.ReadFile(path)
	var doc map[string]json.RawMessage
	if json.Unmarshal(b, &doc) != nil || doc["future"] == nil {
		t.Fatal(string(b))
	}
	args, err := forwardArgs(spec)
	if err != nil || !reflect.DeepEqual(args, []string{"-L", "127.0.0.1:8080:localhost:80", "-R", "127.0.0.1:9090:[::1]:9000"}) {
		t.Fatal(args, err)
	}
	for _, bad := range []string{"L:0:x:1", "L:22:host:65536", "L:22:x:2 L:22:y:3", "R:1:$(cmd):3", "-oProxyCommand=oops"} {
		if err := store.Save(target, bad); err == nil {
			t.Error(bad)
		}
	}
	if got, _ := store.Load(target); got != spec {
		t.Fatal("overwrote valid forwards")
	}
}

func fakeSSH(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nset -eu\nif [ \"$1\" = -G ]; then echo \"stricthostkeychecking ${STRICT:-ask}\"; exit 0; fi\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("HOME", dir)
	return dir
}
func TestSSHStrictAndReconnect(t *testing.T) {
	dir := fakeSSH(t, `printf '%s\n' "$@" >> "$HOME/args"
echo 'ALCOVE-READY testhost'
read -r msg
echo "$msg"`)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	link := Link{Target: Target{"ssh", "dev"}, Forwards: "R:99:localhost:22"}
	count := 0
	err := link.Follow(ctx, func(c io.ReadWriteCloser, id string) error {
		count++
		if _, err := io.WriteString(c, "hello\n"); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(c)
		if id != "testhost" || string(b) != "hello\n" || err != nil {
			t.Fatal(id, string(b), err)
		}
		if count == 2 {
			cancel()
		}
		return nil
	}, func(_ error, d time.Duration) {
		if d != time.Second {
			t.Fatal(d)
		}
	})
	if count != 2 || err != context.Canceled {
		t.Fatal(count, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, flag := range []string{"StrictHostKeyChecking=ask", "ExitOnForwardFailure=no", "UpdateHostKeys=no", "ServerAliveInterval=15", "-R\n127.0.0.1:99:localhost:22", "--\ndev\n"} {
		if strings.Count(string(b), flag) != 2 {
			t.Error(flag)
		}
	}
}
func TestSSHRejectChangedKey(t *testing.T) {
	fakeSSH(t, `echo "Host key verification failed." >&2
exit 255`)
	err := (Link{Target: Target{"ssh", "dev"}}).Follow(t.Context(), nil, func(error, time.Duration) { t.Fatal("retried") })
	if err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatal(err)
	}
	fakeSSH(t, `echo '@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @
Offending ED25519 key in /home/me/.ssh/known_hosts:7
Host key verification failed.' >&2
exit 255`)
	err = (Link{Target: Target{"ssh", "dev"}}).Follow(t.Context(), nil, func(error, time.Duration) { t.Fatal("retried") })
	if err == nil || !strings.Contains(err.Error(), "/home/me/.ssh/known_hosts:7") {
		t.Fatal(err)
	}
}

func TestSSHBootstrap(t *testing.T) {
	dir := fakeSSH(t, `PATH="$HOME:/usr/bin:/bin"; export PATH
for last do :; done
exec sh -c "$last"`)
	for name, source := range map[string]string{
		"uname":     `case "$1" in -s) echo Linux;; -m) echo x86_64;; esac`,
		"sha256sum": `exec shasum -a 256 "$@"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+source), 0700); err != nil {
			t.Fatal(err)
		}
	}
	stage := filepath.Join(dir, "stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	// A fake remote binary that distinguishes the daemon and stdio bridge.
	if err := os.WriteFile(filepath.Join(stage, "alcove"), []byte(`#!/bin/sh
case "$2" in
 status) test -f "$HOME/started" ;;
 stop)
  if [ -f "$HOME/busy" ]; then echo '有 1 个任务在运行' >&2; exit 1; fi
  if [ "$3" = --yes ]; then echo stopped >> "$HOME/stopped"; rm "$HOME/started"; fi ;;
 --managed) echo started >> "$HOME/started" ;;
 attach) echo 'ALCOVE-READY deployed'; cat ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "alcove-host-test-linux-amd64.tar.gz")
	if out, err := exec.Command("tar", "-czf", path, "-C", stage, "alcove").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	link := Link{Target: Target{"ssh", "dev"}, Package: path}
	// The host starts in the background, and writes into dir.
	started := func() {
		t.Helper()
		for range 500 {
			if b, err := os.ReadFile(filepath.Join(dir, "started")); err == nil && string(b) == "started\n" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the host did not start")
	}
	for range 2 {
		conn, id, err := link.Dial(ctx)
		if err != nil || id != "deployed" {
			t.Fatal(id, err)
		}
		if !InfoOf(conn).Managed {
			t.Fatal("deployed host not known as ours")
		}
		if _, err := io.WriteString(conn, "ping\n"); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 5)
		if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != "ping\n" {
			t.Fatal(err, string(reply))
		}
		started()
		conn.Close()
		link.Package = ""
	}
	if b, err := os.ReadFile(filepath.Join(dir, "started")); err != nil || string(b) != "started\n" {
		t.Fatal(err, string(b))
	}

	// An update waits for running tasks, and changes nothing until then.
	current := func() string {
		t.Helper()
		p, err := os.Readlink(filepath.Join(dir, ".alcove-host", "current"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := current()
	link.Package, link.Update = path, true
	if err := os.WriteFile(filepath.Join(dir, "busy"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := link.Dial(ctx)
	if stop := (permanent{}); err == nil || !errors.As(err, &stop) || !strings.Contains(err.Error(), "任务在运行") || current() != first {
		t.Fatal("updated a busy host", err, current())
	}
	os.Remove(filepath.Join(dir, "busy"))
	conn, _, err := link.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if previous, err := os.Readlink(filepath.Join(dir, ".alcove-host", "previous")); err != nil || previous != first || current() == first {
		t.Fatal("not switched", previous, current(), err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "stopped")); string(b) != "stopped\n" {
		t.Fatalf("stops: %q", b)
	}
	started()
}

func TestSSHAskpass(t *testing.T) {
	t.Setenv("SSH_ASKPASS", "")
	t.Setenv("DISPLAY", "")
	cmd := exec.Command("ssh")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := askpass(ctx, cmd, func(_ context.Context, p Prompt) (string, bool) {
		if p.Mode == HostKey {
			return "yes", true
		}
		return "once", p.Text == "OTP"
	}); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, v := range cmd.Env {
		k, s, _ := strings.Cut(v, "=")
		vars[k] = s
	}
	// What OpenSSH before 8.4 wants set before it runs a helper.
	if vars["DISPLAY"] == "" || vars["SSH_ASKPASS"] == "" {
		t.Fatal(vars["DISPLAY"], vars["SSH_ASKPASS"])
	}
	c, err := net.DialTimeout("tcp", vars[helperAddr], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var known strings.Builder
	if err = answer(c, challenge{vars[helperToken], Prompt{Text: "Are you sure you want to continue connecting (yes/no/[fingerprint])? "}}, &known); err != nil || known.String() != "yes\n" {
		t.Fatal("first contact not recognised", err)
	}
	c.Close()
	for _, token := range []string{"wrong", vars[helperToken]} {
		c, err := net.DialTimeout("tcp", vars[helperAddr], time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err = answer(c, challenge{token, Prompt{Text: "OTP"}}, &out)
		c.Close()
		if token == "wrong" {
			if err == nil || out.Len() > 0 {
				t.Fatal("accepted untrusted helper")
			}
		} else if err != nil || out.String() != "once\n" {
			t.Fatal(err)
		}
	}
}

func TestWSLTransport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake wsl.exe")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "wsl.exe"), []byte(`#!/bin/sh
set -eu
case "$1" in
 --list)
  test "$2" = --quiet
  printf 'Ubuntu Dev\r\ndocker-desktop\r\n'
  ;;
 --distribution)
  test "$2" = "Ubuntu Dev"
  test "$3 $4 $5" = "--exec sh -c"
  case "$6" in 'eval "$(echo '*' | base64 -d)"') ;; *) exit 1 ;; esac
  echo 'ALCOVE-READY wsl-test'
  read -r msg
  echo "$msg"
  ;;
 *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	targets, err := WSL(ctx, false)
	if err != nil || !slices.Equal(targets, []Target{{"wsl", "Ubuntu Dev"}}) {
		t.Fatal(targets, err)
	}
	conn, id, err := (Link{Target: targets[0]}).Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = io.WriteString(conn, "hello\n"); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil || id != "wsl-test" || string(reply) != "hello\n" {
		t.Fatal(id, string(reply), err)
	}
}

// The user's own policy stays, except that a changed key is never let by.
func TestHostKeyPolicy(t *testing.T) {
	fakeSSH(t, "exit 1")
	for strict, want := range map[string]string{"ask": "ask", "true": "yes", "yes": "yes", "accept-new": "accept-new", "false": "accept-new", "no": "accept-new", "odd": "ask"} {
		t.Setenv("STRICT", strict)
		if got := hostKeyOption(t.Context(), "dev"); got != want {
			t.Errorf("%s: %s, want %s", strict, got, want)
		}
	}
}

// A port in use costs that forward and says so; the host still connects.
func TestForwardWarning(t *testing.T) {
	fakeSSH(t, `echo 'Welcome to dev' >&2
echo 'bind [127.0.0.1]:8080: Address already in use' >&2
sleep 0.2
echo 'ALCOVE-READY testhost'
cat`)
	conn, _, err := (Link{Target: Target{"ssh", "dev"}, Forwards: "L:8080:localhost:80"}).Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if w := InfoOf(conn).Warning; !strings.Contains(w, "8080") || strings.Contains(w, "Welcome") {
		t.Fatal(w)
	}
}

func TestConnectedHosts(t *testing.T) {
	store := Store(filepath.Join(t.TempDir(), "forwards.json"))
	dev, ubuntu := Target{"ssh", "dev"}, Target{"wsl", "Ubuntu"}
	if err := store.Save(dev, "L:8080:localhost:80"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		t    Target
		on   bool
		want []Target
	}{{dev, true, []Target{dev}}, {ubuntu, true, []Target{dev, ubuntu}}, {dev, true, []Target{dev, ubuntu}}, {dev, false, []Target{ubuntu}}} {
		if err := store.SetConnected(step.t, step.on); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Connected(); err != nil || !slices.Equal(got, step.want) {
			t.Fatal(got, err)
		}
	}
	if spec, err := store.Load(dev); err != nil || spec != "L:8080:localhost:80" {
		t.Fatal(spec, err)
	}
}
