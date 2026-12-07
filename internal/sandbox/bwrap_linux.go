package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	probeOnce sync.Once
	probeBin  string
	probeErr  error
)

// probe finds bwrap and checks that it can create its namespaces here
// (Ubuntu 24.04's AppArmor may forbid unprivileged user namespaces).
func probe() (string, error) {
	probeOnce.Do(func() {
		bin, err := exec.LookPath("bwrap")
		if err != nil {
			probeErr = errors.New("这台设备没有装 bubblewrap（bwrap），不能开 bot 沙盒")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, bin, "--unshare-all", "--die-with-parent", "--ro-bind", "/", "/", "--", "/bin/true")
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			probeErr = fmt.Errorf("bubblewrap 不能在这台设备上创建沙盒（%s）；检查是否允许非特权用户命名空间", strings.TrimSpace(stderr.String()+" "+err.Error()))
			return
		}
		probeBin = bin
	})
	return probeBin, probeErr
}

func platformKind() string {
	if _, err := probe(); err != nil {
		return "none"
	}
	return "bwrap"
}

func newPlatform(cfg Config) (platform, error) {
	bin, err := probe()
	if err != nil {
		return nil, err
	}
	init := cfg.InitExe
	if init == "" {
		if init, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	return &bwrap{bin: bin, init: canonical(init)}, nil
}

// bwrap starts every command in fresh user, mount, pid, net, ipc and uts
// namespaces with a read-only view of the system, the sandbox's writable
// paths bound in, a seccomp filter and our init process forwarding the
// proxy.
type bwrap struct {
	bin, init string
	args      []string
	filter    []byte
}

func (*bwrap) kind() string        { return "bwrap" }
func (*bwrap) proxyOverUnix() bool { return true }
func (*bwrap) path() string        { return "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" }

const (
	innerInit  = "/run/alcove/init"
	innerProxy = "/run/alcove/proxy.sock"
)

func (b *bwrap) prepare(s *Sandbox, runDir string) error {
	filter, err := seccompFilter()
	if err != nil {
		return err
	}
	b.filter = filter
	a := []string{"--die-with-parent", "--new-session", "--unshare-all", "--hostname", "alcove-sandbox",
		"--ro-bind", "/usr", "/usr", "--ro-bind", "/etc", "/etc", "--ro-bind-try", "/opt", "/opt"}
	for _, d := range []string{"/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"} {
		fi, err := os.Lstat(d)
		switch {
		case err != nil:
		case fi.Mode()&os.ModeSymlink != 0:
			t, err := os.Readlink(d)
			if err == nil {
				a = append(a, "--symlink", t, d)
			}
		case fi.IsDir():
			a = append(a, "--ro-bind", d, d)
		}
	}
	a = append(a, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/run/alcove",
		"--ro-bind", b.init, innerInit, "--bind", s.proxy.socket(), innerProxy)
	// Read-only first: a writable path inside a read-only one (the git
	// objects inside the common dir) is bound over it afterwards.
	for _, p := range s.readable {
		a = append(a, "--ro-bind", p, p)
	}
	for _, p := range s.writable {
		a = append(a, "--bind", p, p)
	}
	// Lock files that do not exist yet cannot be bound; git falls back
	// where it needs them (packed-refs rewrites fail, commits do not).
	for _, f := range s.wfiles {
		if exists(f) {
			a = append(a, "--bind", f, f)
		}
	}
	b.args = append(a, "--remount-ro", "/")
	return nil
}

func (b *bwrap) command(s *Sandbox, argv []string, cwd string, env []string) (*exec.Cmd, func(), error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	go func() {
		w.Write(b.filter)
		w.Close()
	}()
	args := append(append([]string(nil), b.args...), "--chdir", cwd, "--seccomp", "3", "--",
		innerInit, InitArg, strconv.Itoa(innerProxyPort), innerProxy, "--")
	args = append(args, argv...)
	cmd := exec.Command(b.bin, args...)
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{r}
	return cmd, func() { r.Close() }, nil
}
