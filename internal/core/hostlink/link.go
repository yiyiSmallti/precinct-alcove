package hostlink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The launch command is constant. The only input in the shell channel is
// the optional framed package, followed by the host's JSON-RPC stream.
// Leave the server independent of the connection (including WSL sessions).
const bootstrap = `set -eu
umask 077
cd "$HOME"
root="$HOME/.alcove-host"
mkdir -p "$root"
bin="$root/current/alcove"
if [ ! -x "$bin" ]; then
 if command -v alcove >/dev/null; then
   bin=$(command -v alcove)
 elif [ "$(uname -s)" = Darwin ] && [ -x /Applications/Alcove.app/Contents/MacOS/Alcove ]; then
   bin=/Applications/Alcove.app/Contents/MacOS/Alcove
 else
   case "$(uname -s)-$(uname -m)" in
     Linux-x86_64) arch=amd64 ;;
     Linux-aarch64|Linux-arm64) arch=arm64 ;;
     *) echo '请先在远端安装 Alcove' >&2; exit 64 ;;
   esac
   echo "ALCOVE-PACKAGE linux-$arch"
   read -r size sum
   slot=$(mktemp -d "$root/package.XXXXXXXX")
   head -c "$size" > "$slot/pkg.tgz"
   (cd "$slot"; printf '%s  pkg.tgz\n' "$sum" | sha256sum -c - >/dev/null; tar xzf pkg.tgz; test -x ./alcove)
   ln -sn "$slot" "$root/current" || test -x "$bin"
 fi
fi
# Older versions treat any --host subcommand as a foreground start.
if ! LC_ALL=C grep -aq 'ALCOVE-READY' "$bin"; then
 echo '请先在远端安装支持 attach 的 Alcove 版本' >&2
 exit 64
fi
export ALCOVE_DATA_DIR="$root/data"
if ! "$bin" --host status >/dev/null 2>&1; then
 if command -v setsid >/dev/null; then
   nohup setsid "$bin" --host --managed </dev/null >>"$root/start.log" 2>&1 &
 else
   nohup "$bin" --host --managed </dev/null >>"$root/start.log" 2>&1 &
 fi
fi
exec "$bin" --host attach`

type Link struct {
	Target   Target
	Forwards string
	Package  string
	Ask      Ask
}

func (l Link) command(ctx context.Context) (*exec.Cmd, error) {
	if !l.Target.valid() {
		return nil, errors.New("无效的主机名称")
	}
	if l.Target.Kind == "wsl" {
		return exec.CommandContext(ctx, "wsl.exe", "--distribution", l.Target.Name, "--exec", "sh", "-c", bootstrap), nil
	}
	fwd, err := forwardArgs(l.Forwards)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-T", "-S", "none", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no",
		"-o", "BatchMode=no", "-o", "ConnectTimeout=30", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3", "-o", "ExitOnForwardFailure=yes", "-o", "RemoteCommand=none",
	}
	args = append(args, fwd...)
	args = append(args, "--", l.Target.Name, "sh -c '"+strings.ReplaceAll(bootstrap, "'", "'\\''")+"'")
	return exec.CommandContext(ctx, "ssh", args...), nil
}

type stream struct {
	io.Reader
	io.WriteCloser
	cancel context.CancelFunc
	once   sync.Once
	cmd    *exec.Cmd
}

func (s *stream) Close() error {
	s.once.Do(func() { s.cancel(); s.WriteCloser.Close(); s.cmd.Wait() })
	return nil
}

type diagnostic struct{ buf bytes.Buffer }

func (d *diagnostic) Write(p []byte) (int, error) {
	if n := 4096 - d.buf.Len(); n > 0 {
		d.buf.Write(p[:min(n, len(p))])
	}
	return len(p), nil
}

type permanent struct{ error }

func (l Link) upload(w io.Writer, platform string) error {
	if platform != "linux-amd64" && platform != "linux-arm64" {
		return permanent{errors.New("未知的部署平台")}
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

func (l Link) Dial(ctx context.Context) (io.ReadWriteCloser, string, error) {
	life, cancel := context.WithCancel(ctx)
	cmd, err := l.command(life)
	if err != nil {
		cancel()
		return nil, "", permanent{err}
	}
	promptCtx, stopPrompt := context.WithCancel(life)
	defer stopPrompt()
	if l.Target.Kind == "ssh" {
		if err = askpass(promptCtx, cmd, l.Ask); err != nil {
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
	timer := time.AfterFunc(3*time.Minute, cancel)
	defer timer.Stop()
	uploaded := false
	for range 32 {
		line, e := br.ReadSlice('\n')
		if e != nil {
			err = e
			break
		}
		msg := strings.TrimSpace(string(line))
		if id, ok := strings.CutPrefix(msg, "ALCOVE-READY "); ok && alias.MatchString(id) {
			return s, id, nil
		}
		if platform, ok := strings.CutPrefix(msg, "ALCOVE-PACKAGE "); ok && !uploaded {
			uploaded = true
			if err = l.upload(w, platform); err != nil {
				break
			}
		}
	}
	s.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, "", err
	}
	reason := strings.TrimSpace(diag.buf.String())
	if reason == "" {
		reason = "未收到宿主就绪信号，请检查 ~/.alcove-host/start.log"
	}
	err = errors.New(reason)
	for _, word := range []string{"host key verification failed", "remote host identification has changed", "permission denied", "forwarding failed", "address already in use", "请先在远端安装"} {
		if strings.Contains(strings.ToLower(reason), word) {
			return nil, "", permanent{err}
		}
	}
	return nil, "", err
}

var delays = []time.Duration{1, 2, 5, 5, 10, 10, 10, 30, 30}

// Follow keeps an established connection alive. Failed authentication is
// terminal. A short-lived success resets the failure count but not the delay.
func (l Link) Follow(ctx context.Context, serve func(io.ReadWriteCloser, string) error, retry func(error, time.Duration)) error {
	var identity string
	failures, step := 0, 0
	for {
		conn, id, err := l.Dial(ctx)
		if err == nil {
			if identity != "" && identity != id {
				conn.Close()
				return errors.New("宿主身份已变化，已停止自动连接")
			}
			identity = id
			start := time.Now()
			err = serve(conn, id)
			conn.Close()
			if err == nil {
				failures = 0
				if time.Since(start) >= time.Minute {
					step = 0
				}
				err = errors.New("与宿主的连接已断开")
			} else {
				failures++
			}
		} else {
			failures++
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var stop permanent
		if errors.As(err, &stop) || failures > len(delays) {
			return err
		}
		wait := delays[min(step, len(delays)-1)] * time.Second
		step++
		retry(err, wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
