package hostlink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The launch command is constant but for the update switch. The only input in
// the shell channel is the optional framed package, followed by the host's
// JSON-RPC stream. The server is independent of the connection (including WSL
// sessions). An update is staged first and refused while tasks run, so a
// failed upload leaves the working host alone; the slot it replaces is kept.
const bootstrap = `set -eu
umask 077
cd "$HOME"
root="$HOME/.alcove-host"
mkdir -p "$root"
bin="$root/current/alcove"
deploy() {
 case "$(uname -s)-$(uname -m)" in
   Linux-x86_64) arch=amd64 ;;
   Linux-aarch64|Linux-arm64) arch=arm64 ;;
   *) echo '请先在远端安装 Alcove' >&2; exit 64 ;;
 esac
 slot=$(mktemp -d "$root/package.XXXXXXXX")
 trap 'rm -rf "$slot"' EXIT
 echo "ALCOVE-PACKAGE linux-$arch"
 read -r size sum
 head -c "$size" > "$slot/pkg.tgz"
 (cd "$slot"; printf '%s  pkg.tgz\n' "$sum" | sha256sum -c - >/dev/null; tar xzf pkg.tgz; rm pkg.tgz; test -x ./alcove)
 trap - EXIT
}
activate() {
 if [ -L "$root/current" ]; then ln -sfn "$(readlink "$root/current")" "$root/previous"; fi
 ln -sfn "$slot" "$root/current"
 for old in "$root"/package.*; do
   if [ "$old" = "$slot" ] || [ "$old" = "$(readlink "$root/previous" || true)" ]; then continue; fi
   if [ -n "$(find "$old" -maxdepth 0 -type d -mmin +1440)" ]; then rm -rf "$old"; fi
 done
}
if [ ! -x "$bin" ]; then
 if command -v alcove >/dev/null; then
   bin=$(command -v alcove)
 elif [ "$(uname -s)" = Darwin ] && [ -x /Applications/Alcove.app/Contents/MacOS/Alcove ]; then
   bin=/Applications/Alcove.app/Contents/MacOS/Alcove
 else
   deploy
   activate
 fi
fi
# Older versions treat any --host subcommand as a foreground start.
if ! LC_ALL=C grep -aq 'ALCOVE-READY' "$bin"; then
 echo '请先在远端安装支持 attach 的 Alcove 版本' >&2
 exit 64
fi
# The sshd process of this connection, found by walking up from the shell. One
# this desktop recorded earlier and that still runs is left from a network
# failure. Its start time tells it from a later process of the same number.
if [ -n "$client" ]; then
 pid=$PPID
 for _ in 1 2 3 4; do
   case "$(ps -o comm= -p "$pid" 2>/dev/null || true)" in
     *sshd*)
       mkdir -p "$root/links"
       old=; since=
       if [ -f "$root/links/$client" ]; then { read -r old; read -r since; } < "$root/links/$client" || true; fi
       case "$old" in ''|*[!0-9]*|0|1|"$pid") old= ;; esac
       if [ -n "$old" ] && [ -n "$since" ] && [ "$(ps -o lstart= -p "$old" 2>/dev/null | tr -s ' ' | sed 's/^ //;s/ $//')" = "$since" ]; then
         case "$(ps -o comm= -p "$old" 2>/dev/null || true)" in
           *sshd*)
             if kill "$old" 2>/dev/null; then
               for _ in 1 2 3 4 5 6 7 8 9 10; do
                 if ! kill -0 "$old" 2>/dev/null; then echo ALCOVE-FREED; break; fi
                 sleep 0.2
               done
             fi ;;
         esac
       fi
       { echo "$pid"; ps -o lstart= -p "$pid" | tr -s ' ' | sed 's/^ //;s/ $//'; } > "$root/links/$client" || true
       break ;;
   esac
   pid=$(ps -o ppid= -p "$pid" 2>/dev/null | tr -d ' ' || true)
   case "$pid" in ''|0|1) break ;; esac
 done
fi
ours() { ALCOVE_DATA_DIR="$root/data" "$bin" --host "$@"; }
if [ "$bin" = "$root/current/alcove" ]; then
 echo ALCOVE-MANAGED
 if [ "$update" = 1 ]; then
   if ours status >/dev/null 2>&1; then ours stop --dry-run >/dev/null; fi
   deploy
   # Switched before the stop: whoever starts the host next gets the new one.
   activate
   if ours status >/dev/null 2>&1; then ours stop --yes >/dev/null; fi
 fi
fi
if ! ours status >/dev/null 2>&1; then
 # A service the user installed on this computer already serves it.
 if "$bin" --host status >/dev/null 2>&1; then exec "$bin" --host attach; fi
 export ALCOVE_DATA_DIR="$root/data"
 if command -v setsid >/dev/null; then
   nohup setsid "$bin" --host --managed </dev/null >>"$root/start.log" 2>&1 &
 else
   nohup "$bin" --host --managed </dev/null >>"$root/start.log" 2>&1 &
 fi
fi
export ALCOVE_DATA_DIR="$root/data"
exec "$bin" --host attach`

type Link struct {
	Target   Target
	Forwards string
	// Package is the Linux host package to deploy when the remote has none;
	// empty asks Fetch for the one matching this build.
	Package string
	Fetch   func(ctx context.Context, platform string) (string, error)
	// Update replaces the package this desktop deployed, unless tasks run.
	Update bool
	// Client names this desktop on the remote: a connection of its own that a
	// network failure left there is ended, as it still holds the ports of
	// "remote to local" forwards. Empty leaves everything alone.
	Client string
	Ask    Ask
	// Wake tells Follow that the network came back or the computer woke up.
	Wake <-chan struct{}
	// Progress says what a connection that takes long is doing.
	Progress func(string)
	// deploying is set from the remote's request for a package until it is up.
	deploying *atomic.Bool
}

func (l Link) progress(s string) {
	if l.Progress != nil {
		l.Progress(s)
	}
}

// script is the remote command. Base64 keeps it intact through whatever the
// account's login shell is (fish, csh) and through wsl.exe's quoting.
func (l Link) script() string {
	update := "0"
	if l.Update {
		update = "1"
	}
	client := ""
	if l.Client != "" && l.Target.Kind == "ssh" {
		client = fmt.Sprintf("%x", sha256.Sum256([]byte(l.Client+"/"+l.Target.ID())))[:32]
	}
	b := base64.StdEncoding.EncodeToString([]byte("update=" + update + "\nclient=" + client + "\n" + bootstrap))
	return `eval "$(echo ` + b + ` | base64 -d)"`
}

// hostKeyOption keeps the user's StrictHostKeyChecking, so a strict policy
// still refuses new hosts and the default asks. A configuration that turns
// the check off may not hide a changed key from Alcove.
func hostKeyOption(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sshBinary(), "-G", "--", name)
	hideWindow(cmd)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	for line := range strings.Lines(strings.ToLower(string(out))) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if key != "stricthostkeychecking" {
			continue
		}
		switch value {
		case "yes", "true":
			return "yes"
		case "no", "off", "false", "accept-new":
			return "accept-new"
		}
	}
	return "ask"
}

func (l Link) command(ctx context.Context) (*exec.Cmd, error) {
	if !l.Target.valid() {
		return nil, errors.New("无效的主机名称")
	}
	if l.Target.Kind == "wsl" {
		return wslCommand(ctx, "--distribution", l.Target.Name, "--exec", "sh", "-c", l.script()), nil
	}
	fwd, err := forwardArgs(l.Forwards)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-T", "-S", "none", "-o", "StrictHostKeyChecking=" + hostKeyOption(ctx, l.Target.Name), "-o", "UpdateHostKeys=no",
		"-o", "BatchMode=no", "-o", "ConnectTimeout=30", "-o", "ServerAliveInterval=15",
		// A port in use loses that forward, not the host.
		"-o", "ServerAliveCountMax=3", "-o", "ExitOnForwardFailure=no", "-o", "RemoteCommand=none", "-o", "ForwardX11=no",
	}
	args = append(args, fwd...)
	args = append(args, "--", l.Target.Name, "sh -c '"+l.script()+"'")
	cmd := exec.CommandContext(ctx, sshBinary(), args...)
	hideWindow(cmd)
	return cmd, nil
}

type stream struct {
	io.Reader
	io.WriteCloser
	cancel context.CancelFunc
	once   sync.Once
	cmd    *exec.Cmd
	info   Info
}

// Info is what a connection learnt while it was set up.
type Info struct {
	// Managed: the host runs the package this desktop deployed.
	Managed bool
	// Warning names port forwards that could not start.
	Warning string
	// stale: a "remote to local" forward failed while an earlier connection
	// of this desktop, ended since, held its port.
	stale bool
}

// InfoOf is the Info of a connection Follow handed out.
func InfoOf(c io.ReadWriteCloser) Info {
	if s, ok := c.(*stream); ok {
		return s.info
	}
	return Info{}
}

func (s *stream) Close() error {
	s.once.Do(func() { s.cancel(); s.WriteCloser.Close(); s.cmd.Wait() })
	return nil
}

type diagnostic struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (d *diagnostic) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n := 4096 - d.buf.Len(); n > 0 {
		d.buf.Write(p[:min(n, len(p))])
	}
	return len(p), nil
}

func (d *diagnostic) text() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.TrimSpace(decode(d.buf.Bytes()))
}

// forwardWarning picks ssh's complaints about forwards out of its messages.
func forwardWarning(text string) string {
	var lines []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "bind ") || strings.Contains(low, "cannot listen to port") || strings.Contains(low, "forwarding failed") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "部分端口转发没有启动：" + strings.Join(lines, "；")
}

type permanent struct{ error }

func (l Link) upload(ctx context.Context, w io.Writer, platform string) error {
	if platform != "linux-amd64" && platform != "linux-arm64" {
		return permanent{errors.New("未知的部署平台")}
	}
	if l.Package == "" && l.Fetch != nil {
		l.progress("正在下载 " + platform + " 宿主包…")
		path, err := l.Fetch(ctx, platform)
		if err != nil {
			return permanent{fmt.Errorf("下载宿主包失败：%w。也可以自己下载后填写本机路径", err)}
		}
		l.Package = path
	}
	if l.Package == "" {
		return permanent{fmt.Errorf("请填写本机的 %s 宿主 .tar.gz 包路径，或先在远端安装 alcove", platform)}
	}
	f, err := os.Open(l.Package)
	if err != nil {
		return permanent{err}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !strings.HasSuffix(st.Name(), ".tar.gz") || st.Size() == 0 {
		return permanent{errors.New("请选择 Linux 宿主包（.tar.gz）")}
	}
	for _, arch := range []string{"linux-arm64", "linux-amd64"} {
		if strings.Contains(st.Name(), arch) && arch != platform {
			return permanent{fmt.Errorf("远端需要 %s 包", platform)}
		}
	}
	l.progress("正在部署到远端…")
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w, "%d %x\n", size, h.Sum(nil)); err != nil {
		return err
	}
	_, err = io.CopyN(w, f, size)
	return err
}

// changedKey says what to do about ssh's page-long warning.
func changedKey(reason string) string {
	where := "known_hosts"
	for line := range strings.Lines(reason) {
		if _, at, ok := strings.Cut(strings.TrimSpace(line), " key in "); ok && strings.HasPrefix(strings.TrimSpace(line), "Offending") {
			where = at
		}
	}
	return "主机密钥和保存的不一致，已拒绝连接，可能有人冒充这台主机。确认是你重装了它之后，删掉 " + where + " 这一行再连接"
}

// progressWriter reports each write that went through.
type progressWriter struct {
	io.Writer
	wrote func()
}

func (p progressWriter) Write(b []byte) (int, error) {
	n, err := p.Writer.Write(b)
	p.wrote()
	return n, err
}

// Dial connects. Forwards are bound before the remote command runs, so a port
// that only an earlier connection of ours held is free for a second try.
func (l Link) Dial(ctx context.Context) (io.ReadWriteCloser, string, error) {
	conn, id, err := l.dial(ctx)
	if err == nil && InfoOf(conn).stale {
		conn.Close()
		l.Update = false
		return l.dial(ctx)
	}
	return conn, id, err
}

func (l Link) dial(ctx context.Context) (io.ReadWriteCloser, string, error) {
	life, cancel := context.WithCancel(ctx)
	cmd, err := l.command(life)
	if err != nil {
		cancel()
		return nil, "", permanent{err}
	}
	promptCtx, stopPrompt := context.WithCancel(life)
	defer stopPrompt()
	// Setup may take long (a package over a slow line, a person finding their
	// key) but not stand still: every sign of progress winds the timer again.
	const idle = 3 * time.Minute
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	if l.Target.Kind == "ssh" {
		ask := l.Ask
		if ask != nil {
			ask = func(ctx context.Context, p Prompt) (string, bool) {
				timer.Reset(idle)
				defer timer.Reset(idle)
				return l.Ask(ctx, p)
			}
		}
		if err = askpass(promptCtx, cmd, ask); err != nil {
			cancel()
			return nil, "", permanent{err}
		}
	}
	var diag diagnostic
	cmd.Stderr = &diag
	cmd.WaitDelay = time.Second
	w, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, "", err
	}
	r, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		w.Close()
		return nil, "", err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		w.Close()
		r.Close()
		return nil, "", permanent{err}
	}
	context.AfterFunc(life, func() { r.Close() })
	br := bufio.NewReaderSize(r, 8192)
	s := &stream{Reader: br, WriteCloser: w, cancel: cancel, cmd: cmd}
	uploaded, freed := false, false
	for range 32 {
		line, e := br.ReadSlice('\n')
		if e != nil {
			err = e
			break
		}
		timer.Reset(idle)
		msg := strings.TrimSpace(string(line))
		if msg == "ALCOVE-MANAGED" {
			s.info.Managed = true
		}
		if msg == "ALCOVE-FREED" {
			freed = true
		}
		if id, ok := strings.CutPrefix(msg, "ALCOVE-READY "); ok && alias.MatchString(id) {
			if freed {
				time.Sleep(200 * time.Millisecond) // stderr is read on the side
			}
			s.info.Warning = forwardWarning(diag.text())
			s.info.stale = freed && strings.Contains(strings.ToLower(s.info.Warning), "remote port forwarding failed")
			return s, id, nil
		}
		if platform, ok := strings.CutPrefix(msg, "ALCOVE-PACKAGE "); ok && !uploaded {
			uploaded = true
			if l.deploying != nil {
				l.deploying.Store(true)
				defer l.deploying.Store(false)
			}
			timer.Stop() // the download has its own limits
			err = l.upload(life, progressWriter{w, func() { timer.Reset(idle) }}, platform)
			timer.Reset(idle)
			if err != nil {
				break
			}
			l.progress("正在启动远端宿主…")
		}
	}
	s.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, "", err
	}
	reason := diag.text()
	if reason == "" {
		reason = "未收到宿主就绪信号，请检查 ~/.alcove-host/start.log"
	}
	if strings.Contains(reason, "REMOTE HOST IDENTIFICATION HAS CHANGED") {
		return nil, "", permanent{errors.New(changedKey(reason))}
	}
	err = errors.New(reason)
	for _, word := range []string{"host key verification failed", "remote host identification has changed", "permission denied", "请先在远端安装", "任务在运行"} {
		if strings.Contains(strings.ToLower(reason), word) {
			return nil, "", permanent{err}
		}
	}
	return nil, "", err
}
