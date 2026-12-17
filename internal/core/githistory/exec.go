package githistory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

var hexOIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$|^[0-9a-fA-F]{64}$`)

// IsFullOID reports whether s is a valid 40- or 64-char hexadecimal Git object ID.
func IsFullOID(s string) bool {
	return hexOIDPattern.MatchString(s)
}

// ShortHash returns the 7-character display prefix of a commit hash.
func ShortHash(hash string) string {
	if len(hash) <= 7 {
		return hash
	}
	return hash[:7]
}

// IsSafeRef rejects option-like and whitespace-containing ref strings.
func IsSafeRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "^") || strings.Contains(ref, "..") {
		return false
	}
	for _, r := range ref {
		if r <= 32 || r == 127 {
			return false
		}
	}
	return true
}

type gitError struct {
	args   []string
	stderr string
	stdout string
	err    error
}

func (e *gitError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = strings.TrimSpace(e.stdout)
	}
	if msg == "" {
		return fmt.Sprintf("git %s: %v", strings.Join(e.args, " "), e.err)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), msg)
}

func (e *gitError) Unwrap() error { return e.err }

type runOpts struct {
	stdin    string
	extraEnv []string
	maxBytes int // 0 means default limit (32 MiB)
}

// writeOpts lets a confirmed action fetch objects a partial clone lacks.
// Browsing must not reach the network, so reads leave that off.
var writeOpts = runOpts{extraEnv: []string{"GIT_NO_LAZY_FETCH=0"}}

var errOutputTooLarge = errors.New("Git 输出过大，无法显示")

func gitArgs(args []string) []string {
	if runtime.GOOS == "windows" {
		return append([]string{"-c", "core.longpaths=true"}, args...)
	}
	return args
}

func gitEnv(extra []string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(extra)+3)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		// A parent Git process (e.g. a hook) must never redirect a command
		// away from the worktree the user is looking at.
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX", "GIT_NAMESPACE", "LC_ALL", "LANG", "GIT_TERMINAL_PROMPT", "GIT_OPTIONAL_LOCKS", "GIT_NO_LAZY_FETCH":
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
	out = append(out, extra...)
	return out
}

type configKey struct{}

// WithConfig puts options before every git command run with ctx, such as the
// project's own commit author.
func WithConfig(ctx context.Context, config []string) context.Context {
	return context.WithValue(ctx, configKey{}, config)
}

func gitCommand(ctx context.Context, dir string, args []string, opts runOpts) *exec.Cmd {
	if config, _ := ctx.Value(configKey{}).([]string); len(config) > 0 {
		args = append(slices.Clone(config), args...)
	}
	cmd := exec.CommandContext(ctx, "git", gitArgs(args)...)
	cmd.Dir = dir
	cmd.Env = gitEnv(opts.extraEnv)
	hideWindow(cmd)
	if opts.stdin != "" {
		cmd.Stdin = strings.NewReader(opts.stdin)
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func runGit(ctx context.Context, dir string, args []string, opts runOpts) ([]byte, []byte, error) {
	cmd := gitCommand(ctx, dir, args, opts)
	limit := opts.maxBytes
	if limit <= 0 {
		limit = 32 << 20
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderrBuf, limit: 1 << 20}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	stdout, overflow, readErr := readLimited(stdoutPipe, limit)
	if overflow {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, stderrBuf.Bytes(), errOutputTooLarge
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, stderrBuf.Bytes(), readErr
	}
	if waitErr != nil {
		return stdout, stderrBuf.Bytes(), &gitError{
			args:   args,
			stderr: stderrBuf.String(),
			stdout: string(stdout),
			err:    waitErr,
		}
	}
	return stdout, stderrBuf.Bytes(), nil
}

func readLimited(r io.Reader, limit int) ([]byte, bool, error) {
	lr := io.LimitReader(r, int64(limit)+1)
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, false, err
	}
	if len(b) > limit {
		return nil, true, nil
	}
	return b, false, nil
}

type limitedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	rem := l.limit - l.w.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = l.w.Write(p[:rem])
		} else {
			_, _ = l.w.Write(p)
		}
	}
	return len(p), nil
}

// RepoRoot returns the top-level Git repository directory containing dir.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("本机未安装 git")
	}
	out, _, err := runGit(ctx, dir, []string{"rev-parse", "--show-toplevel"}, runOpts{})
	if err != nil {
		return "", errors.New("当前目录不是 Git 仓库")
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", errors.New("当前目录不是 Git 仓库")
	}
	return root, nil
}
