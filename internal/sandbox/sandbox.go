// Package sandbox runs a bot's commands inside the device's system sandbox
// (ADR 0012 §5, phase B3): Seatbelt on macOS, bubblewrap with seccomp on
// Linux. A sandbox may write only the bot's home and the card's worktree
// (with the git common-dir parts a commit needs), reaches the network only
// through a per-sandbox HTTP(S) proxy that admits the bot's allow-listed
// domains, receives named secrets as environment variables and has every
// known secret value replaced by «secret:<name>» in what it gives back, and
// is killed once the card's wall-clock limit runs out.
//
// The package is a host component on its own: the bot engine (B1), the board
// (B2) and the remote protocol (B4) call Manager.Open / Sandbox.Exec, the
// local form of sandbox.open / sandbox.exec in the ADR.
package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// DefaultWallTime is a card's wall-clock limit when the bot sets none.
const DefaultWallTime = 2 * time.Hour

// SecretKeyPrefix is how bot secrets are named in the system credential
// store (service "Alcove"): bot-secret/<name>. Secrets never leave the
// device they are stored on.
const SecretKeyPrefix = "bot-secret/"

// Policy is what one sandbox may do (sandbox.open's policy).
type Policy struct {
	BotID  string `json:"botId"`
	CardID string `json:"cardId"`
	// Worktree is the card's git worktree, writable together with the
	// common-dir parts a commit inside it writes; "" when none.
	Worktree string `json:"worktree,omitempty"`
	// Repo is the repository the worktree belongs to (its main checkout or
	// .git directory), from the host's own records, never from the bot: a
	// sandbox can rewrite the worktree's .git file, so the git paths it may
	// write are derived from Repo and checked against it.
	Repo string `json:"repo,omitempty"`
	// ReadOnly are extra paths the sandbox may read (the runtime a script
	// needs). The bot's scripts/ and skills/ are always readable.
	ReadOnly []string `json:"readOnly,omitempty"`
	// Network is permissions.network: host names, "*.example.com" for its
	// subdomains, or "*" for any host (only after the owner ticked it).
	Network []string `json:"network,omitempty"`
	// Secrets are permissions.secrets: names looked up in this device's
	// credential store and handed to processes as environment variables.
	Secrets []string `json:"secrets,omitempty"`
	// WallTime is budget.wallTime; 0 means DefaultWallTime.
	WallTime time.Duration `json:"wallTime,omitempty"`
}

// Config wires a Manager into the host.
type Config struct {
	// DataDir is <数据目录>; bots live in <DataDir>/bots/<id>/.
	DataDir string
	// RunDir holds per-sandbox sockets and profiles.
	RunDir string
	// Secrets is the device's credential store.
	Secrets credentials.SecretStore
	// Upstream returns the user's network proxy for outbound traffic; nil
	// connects directly.
	Upstream func(ctx context.Context) (Upstream, error)
	// InitExe is the executable that runs InitMain inside a Linux sandbox;
	// "" uses alcove-sandbox-init next to Alcove, else Alcove itself.
	InitExe string
}

// Upstream is the user's network proxy, kept apart per kind of traffic as
// the user set it: HTTP for plain requests, HTTPS for CONNECT tunnels. Both
// must be http:// URLs; nil means direct.
type Upstream struct {
	HTTP, HTTPS *url.URL
	// Bypass reports targets reached directly (NO_PROXY); may be nil.
	Bypass func(host, port string) bool
}

// Manager opens sandboxes on this device.
type Manager struct {
	cfg Config
	mu  sync.Mutex
	all map[string]*Sandbox
}

// NewManager returns a Manager for cfg.
func NewManager(cfg Config) *Manager { return &Manager{cfg: cfg, all: map[string]*Sandbox{}} }

// Kind is this device's sandbox for the placement facts: seatbelt, bwrap or
// none. It probes the system once.
func (m *Manager) Kind() string { return platformKind() }

// BotDir is <数据目录>/bots/<id>.
func (m *Manager) BotDir(botID string) string { return filepath.Join(m.cfg.DataDir, "bots", botID) }

// Home is the bot's writable home on this device.
func (m *Manager) Home(botID string) string { return filepath.Join(m.BotDir(botID), "home") }

// Get returns an open sandbox by id; ended ones are forgotten.
func (m *Manager) Get(id string) *Sandbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.all[id]
}

// CloseAll ends every open sandbox (the host is quitting).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	open := make([]*Sandbox, 0, len(m.all))
	for _, s := range m.all {
		open = append(open, s)
	}
	m.mu.Unlock()
	for _, s := range open {
		s.end("closed", "Alcove 退出")
	}
}

// Status is a sandbox's lifecycle. State is open, closed or failed; a
// failed sandbox carries the reason the card shows.
type Status struct {
	ID       string    `json:"sandboxId"`
	BotID    string    `json:"botId"`
	CardID   string    `json:"cardId"`
	Platform string    `json:"platform"`
	State    string    `json:"state"`
	Reason   string    `json:"reason,omitempty"`
	OpenedAt time.Time `json:"openedAt"`
	EndedAt  time.Time `json:"endedAt,omitempty"`
}

// Sandbox is one open sandbox: a bot working on one card.
type Sandbox struct {
	m        *Manager
	pol      Policy
	plat     platform
	home     string
	readable []string // canonical, read-only
	writable []string // canonical directories, read-write
	wfiles   []string // canonical files that may be created (lock files)
	env      []string
	secrets  []secretValue
	proxy    *proxy
	record   *record
	onEnd    func(Status)

	mu      sync.Mutex
	status  Status
	running map[*exec.Cmd]struct{}
	execs   sync.WaitGroup
	timer   *time.Timer
	ended   chan struct{}
}

type secretValue struct{ name, env, value string }

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// trialPattern is the id of a bot draft being test-run (bots.TrialPrefix):
// a leading dot, then a plain bot id, so never "." or "..".
var trialPattern = regexp.MustCompile(`^\.trial-[a-z0-9][a-z0-9-]{0,39}$`)

// Open starts a sandbox for pol. onEnd (may be nil) runs once when the
// sandbox closes or fails; the board marks the card failed with
// Status.Reason when the wall-clock limit kills it.
func (m *Manager) Open(ctx context.Context, pol Policy, onEnd func(Status)) (*Sandbox, error) {
	if !(idPattern.MatchString(pol.BotID) || trialPattern.MatchString(pol.BotID)) || !idPattern.MatchString(pol.CardID) {
		return nil, errors.New("botId 和 cardId 只能用字母、数字、点、横线和下划线")
	}
	plat, err := newPlatform(m.cfg)
	if err != nil {
		return nil, err
	}
	if err := validateNetwork(pol.Network); err != nil {
		return nil, err
	}
	if pol.WallTime <= 0 {
		pol.WallTime = DefaultWallTime
	}
	id := newID()
	s := &Sandbox{m: m, pol: pol, plat: plat, onEnd: onEnd, running: map[*exec.Cmd]struct{}{}, ended: make(chan struct{})}
	s.status = Status{ID: id, BotID: pol.BotID, CardID: pol.CardID, Platform: plat.kind(), State: "open", OpenedAt: time.Now().UTC()}

	bot := m.BotDir(pol.BotID)
	s.home = filepath.Join(bot, "home")
	for _, d := range []string{s.home, filepath.Join(s.home, ".tmp"), filepath.Join(bot, "runs")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	s.home = canonical(s.home)
	s.writable = []string{s.home}
	for _, d := range []string{"scripts", "skills"} {
		if p := filepath.Join(bot, d); exists(p) {
			s.readable = append(s.readable, canonical(p))
		}
	}
	for _, p := range pol.ReadOnly {
		if !filepath.IsAbs(p) || !exists(p) {
			return nil, fmt.Errorf("只读路径必须是存在的绝对路径：%s", p)
		}
		s.readable = append(s.readable, canonical(p))
	}
	if pol.Worktree != "" {
		if pol.Repo == "" {
			return nil, errors.New("给了 worktree 就要给它所属的仓库（Repo）")
		}
		common, err := worktree.CommonDir(pol.Repo)
		if err != nil {
			return nil, fmt.Errorf("卡片的仓库不可用：%w", err)
		}
		g, err := worktree.GitWritable(pol.Worktree, common)
		if err != nil {
			return nil, fmt.Errorf("卡片的 worktree 不可用：%w", err)
		}
		s.writable = append(s.writable, canonical(pol.Worktree))
		for _, d := range g.Dirs {
			// A bind mount needs the directory to exist; git creates
			// these lazily otherwise.
			_ = os.MkdirAll(d, 0o755)
		}
		s.writable = append(s.writable, g.Dirs...)
		s.wfiles = append(s.wfiles, g.Files...)
		s.readable = append(s.readable, g.Common)
	}
	if err := s.loadSecrets(); err != nil {
		return nil, err
	}
	rec, err := openRecord(filepath.Join(bot, "runs", pol.CardID+"-"+id+".jsonl"), s.redact)
	if err != nil {
		return nil, err
	}
	s.record = rec
	runDir := filepath.Join(m.cfg.RunDir, "sandbox", id)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		rec.close()
		return nil, err
	}
	p, err := startProxy(ctx, runDir, pol.Network, m.cfg.Upstream, func(host string, allowed bool, why string) {
		rec.write(map[string]any{"event": "network", "host": host, "allowed": allowed, "detail": why})
	}, plat.proxyOverUnix())
	if err != nil {
		rec.close()
		os.RemoveAll(runDir)
		return nil, err
	}
	s.proxy = p
	s.env = s.baseEnv()
	if err := plat.prepare(s, runDir); err != nil {
		p.close()
		rec.close()
		os.RemoveAll(runDir)
		return nil, err
	}
	names := make([]string, len(s.secrets))
	for i, v := range s.secrets {
		names[i] = v.name + "→$" + v.env
	}
	rec.write(map[string]any{"event": "open", "sandboxId": id, "botId": pol.BotID, "cardId": pol.CardID, "platform": plat.kind(),
		"home": s.home, "worktree": pol.Worktree, "network": pol.Network, "secrets": names, "wallTime": pol.WallTime.String()})
	m.mu.Lock()
	m.all[id] = s
	m.mu.Unlock()
	s.mu.Lock()
	s.timer = time.AfterFunc(pol.WallTime, func() {
		s.end("failed", fmt.Sprintf("超过墙钟上限 %s，已终止沙盒里的全部进程", humanDuration(pol.WallTime)))
	})
	s.mu.Unlock()
	return s, nil
}

// ID is the sandboxId.
func (s *Sandbox) ID() string { return s.status.ID }

// Home is the sandbox's writable home (canonical).
func (s *Sandbox) Home() string { return s.home }

// Status returns the current lifecycle state.
func (s *Sandbox) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Done is closed when the sandbox has ended.
func (s *Sandbox) Done() <-chan struct{} { return s.ended }

// Close stops every process and the proxy. Closing an ended sandbox is a no-op.
func (s *Sandbox) Close() error {
	s.end("closed", "")
	return nil
}

func (s *Sandbox) end(state, reason string) {
	s.mu.Lock()
	if s.status.State != "open" {
		s.mu.Unlock()
		return
	}
	s.status.State, s.status.Reason, s.status.EndedAt = state, reason, time.Now().UTC()
	st := s.status
	for cmd := range s.running {
		if cmd.Process != nil {
			_ = proctree.KillTree(cmd)
		}
	}
	timer := s.timer
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	s.proxy.close()
	// Let the killed commands write their exit before the record closes.
	waited := make(chan struct{})
	go func() { s.execs.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
	}
	s.record.write(map[string]any{"event": "end", "state": state, "reason": reason})
	s.record.close()
	os.RemoveAll(filepath.Join(s.m.cfg.RunDir, "sandbox", st.ID))
	s.mu.Lock()
	s.env = nil
	s.mu.Unlock()
	s.m.mu.Lock()
	delete(s.m.all, st.ID)
	s.m.mu.Unlock()
	close(s.ended)
	if s.onEnd != nil {
		s.onEnd(st)
	}
}

// ExecRequest is sandbox.exec.
type ExecRequest struct {
	Argv []string `json:"argv"`
	// Cwd must be a writable path of the sandbox; "" is the bot's home.
	Cwd string `json:"cwd,omitempty"`
	// Env adds variables; it may not override what the sandbox sets.
	Env map[string]string `json:"env,omitempty"`
	// Timeout ends this command only; 0 leaves it to the wall-clock limit.
	Timeout time.Duration `json:"timeout,omitempty"`
	Stdin   io.Reader     `json:"-"`
	// OnOutput receives redacted output as it arrives; stream is stdout or stderr.
	OnOutput func(stream string, data []byte) `json:"-"`
}

// Result is how a command ended. Output and Stderr are redacted and keep the
// last MaxOutput bytes each.
type Result struct {
	ExitCode int           `json:"exitCode"`
	Stdout   string        `json:"stdout"`
	Stderr   string        `json:"stderr"`
	Duration time.Duration `json:"duration"`
	// Killed is set when the command did not end by itself; Reason says why.
	Killed bool   `json:"killed,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Truncated is set when a stream was longer than MaxOutput and only its
	// end is kept.
	Truncated bool `json:"truncated,omitempty"`
}

// MaxOutput bounds each stream kept in a Result.
const MaxOutput = 1 << 20

var reservedEnv = map[string]bool{"PATH": true, "HOME": true, "TMPDIR": true, "USER": true, "LOGNAME": true, "SHELL": true}

// Exec runs argv inside the sandbox and waits for it.
func (s *Sandbox) Exec(ctx context.Context, req ExecRequest) (Result, error) {
	if len(req.Argv) == 0 {
		return Result{}, errors.New("argv 不能为空")
	}
	cwd := s.home
	if req.Cwd != "" {
		c := canonical(req.Cwd)
		if !s.writablePath(c) {
			return Result{}, fmt.Errorf("工作目录不在沙盒可写范围内：%s", req.Cwd)
		}
		cwd = c
	}
	s.mu.Lock()
	env := append([]string(nil), s.env...)
	s.mu.Unlock()
	keys := make([]string, 0, len(req.Env))
	for k := range req.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !envName.MatchString(k) || reservedEnv[k] || isProxyVar(k) || loaderVar(k) || strings.HasPrefix(k, "ALCOVE_") || s.secretEnv(k) {
			return Result{}, fmt.Errorf("不能设置环境变量 %s", k)
		}
		env = append(env, k+"="+req.Env[k])
	}
	cmd, cleanup, err := s.plat.command(s, req.Argv, cwd, env)
	if err != nil {
		return Result{}, err
	}
	defer cleanup()
	proctree.OwnProcessGroup(cmd)
	cmd.Stdin = req.Stdin
	out := newCapture("stdout", s, req.OnOutput)
	errw := newCapture("stderr", s, req.OnOutput)
	cmd.Stdout, cmd.Stderr = out, errw

	s.mu.Lock()
	if s.status.State != "open" {
		st := s.status
		s.mu.Unlock()
		return Result{}, fmt.Errorf("沙盒已结束：%s", firstNonEmpty(st.Reason, st.State))
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		s.mu.Unlock()
		return Result{}, fmt.Errorf("沙盒启动失败：%w", err)
	}
	s.running[cmd] = struct{}{}
	s.execs.Add(1)
	s.mu.Unlock()
	defer s.execs.Done()
	s.record.write(map[string]any{"event": "exec", "argv": req.Argv, "cwd": cwd})

	var killReason string
	var killMu sync.Mutex
	kill := func(why string) {
		killMu.Lock()
		if killReason == "" {
			killReason = why
		}
		killMu.Unlock()
		_ = proctree.KillTree(cmd)
	}
	waitDone := make(chan struct{})
	go func() {
		var tc <-chan time.Time
		if req.Timeout > 0 {
			t := time.NewTimer(req.Timeout)
			defer t.Stop()
			tc = t.C
		}
		select {
		case <-waitDone:
		case <-ctx.Done():
			kill("调用方取消")
		case <-tc:
			kill(fmt.Sprintf("命令超过时限 %s，已终止", humanDuration(req.Timeout)))
		case <-s.ended:
		}
	}()
	werr := cmd.Wait()
	close(waitDone)
	s.mu.Lock()
	// Background processes the command left in its group end with it, so
	// none outlives the sandbox's bookkeeping (Close and the wall clock).
	_ = proctree.KillTree(cmd)
	delete(s.running, cmd)
	st := s.status
	s.mu.Unlock()
	out.flush()
	errw.flush()

	res := Result{Stdout: out.String(), Stderr: errw.String(), Duration: time.Since(start), ExitCode: -1,
		Truncated: out.total > MaxOutput || errw.total > MaxOutput}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	killMu.Lock()
	res.Reason = killReason
	killMu.Unlock()
	if res.Reason == "" && st.State != "open" {
		res.Reason = firstNonEmpty(st.Reason, "沙盒已关闭")
	}
	res.Killed = res.Reason != ""
	if werr != nil && cmd.ProcessState == nil {
		return res, werr
	}
	s.record.write(map[string]any{"event": "exit", "argv": req.Argv, "exitCode": res.ExitCode, "killed": res.Killed, "reason": res.Reason,
		"durationMs": res.Duration.Milliseconds(), "stdout": tail(res.Stdout, 4096), "stderr": tail(res.Stderr, 4096)})
	return res, nil
}

// ReadFile reads a file the sandbox can see, from inside the sandbox, so
// the system sandbox decides what is visible. The content is redacted.
func (s *Sandbox) ReadFile(ctx context.Context, path string) (string, error) {
	r, err := s.Exec(ctx, ExecRequest{Argv: []string{"/bin/cat", "--", path}})
	if err != nil {
		return "", err
	}
	if r.ExitCode != 0 {
		return "", fmt.Errorf("读取 %s 失败：%s", path, strings.TrimSpace(r.Stderr))
	}
	if r.Truncated {
		return "", fmt.Errorf("%s 超过 %d MiB，不能整个读出", path, MaxOutput>>20)
	}
	return r.Stdout, nil
}

// WriteFile writes data to path from inside the sandbox.
func (s *Sandbox) WriteFile(ctx context.Context, path string, data []byte) error {
	r, err := s.Exec(ctx, ExecRequest{Argv: []string{"/bin/sh", "-c", `cat > "$1"`, "sh", path}, Stdin: strings.NewReader(string(data))})
	if err != nil {
		return err
	}
	if r.ExitCode != 0 {
		return fmt.Errorf("写入 %s 失败：%s", path, strings.TrimSpace(r.Stderr))
	}
	return nil
}

// listScript prints each entry of $1 followed by a NUL byte, directories
// (not symlinks to them) with a trailing "/", so any name survives.
const listScript = `cd -- "$1" || exit 1
for f in * .[!.]* ..?*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  if [ -d "$f" ] && [ ! -L "$f" ]; then printf '%s/\000' "$f"; else printf '%s\000' "$f"; fi
done`

// List lists a directory from inside the sandbox; directories end in "/".
func (s *Sandbox) List(ctx context.Context, path string) ([]string, error) {
	r, err := s.Exec(ctx, ExecRequest{Argv: []string{"/bin/sh", "-c", listScript, "sh", path}})
	if err != nil {
		return nil, err
	}
	if r.ExitCode != 0 {
		return nil, fmt.Errorf("列出 %s 失败：%s", path, strings.TrimSpace(r.Stderr))
	}
	if r.Truncated {
		return nil, fmt.Errorf("%s 的条目太多，不能一次列出", path)
	}
	names := []string{}
	for _, n := range strings.Split(r.Stdout, "\x00") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SecretEnv is the environment variable a secret named name arrives in:
// upper case, other characters as "_" (github-token → GITHUB_TOKEN).
func SecretEnv(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	e := b.String()
	if e == "" || (e[0] >= '0' && e[0] <= '9') {
		e = "_" + e
	}
	return e
}

func (s *Sandbox) loadSecrets() error {
	seen := map[string]bool{}
	for _, name := range s.pol.Secrets {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		env := SecretEnv(name)
		if reservedEnv[env] || isProxyVar(env) || loaderVar(env) || strings.HasPrefix(env, "ALCOVE_") || s.secretEnv(env) {
			return fmt.Errorf("密钥名 %s 和沙盒保留的或另一把密钥的环境变量冲突", name)
		}
		if s.m.cfg.Secrets == nil {
			return fmt.Errorf("这台设备没有密钥 %s", name)
		}
		v, err := s.m.cfg.Secrets.Get(SecretKeyPrefix + name)
		if errors.Is(err, credentials.ErrNotFound) {
			return fmt.Errorf("这台设备没有密钥 %s", name)
		}
		if err != nil {
			return fmt.Errorf("读取密钥 %s 失败：%w", name, err)
		}
		if len(v) == 0 {
			return fmt.Errorf("密钥 %s 是空的", name)
		}
		s.secrets = append(s.secrets, secretValue{name: name, env: env, value: string(v)})
	}
	// Longer values first, so a secret containing another is replaced whole.
	sort.Slice(s.secrets, func(i, j int) bool { return len(s.secrets[i].value) > len(s.secrets[j].value) })
	return nil
}

func (s *Sandbox) secretEnv(k string) bool {
	for _, v := range s.secrets {
		if v.env == k {
			return true
		}
	}
	return false
}

// redact replaces every known secret value with «secret:<name>».
func (s *Sandbox) redact(text string) string {
	for _, v := range s.secrets {
		text = strings.ReplaceAll(text, v.value, "«secret:"+v.name+"»")
	}
	return text
}

func (s *Sandbox) baseEnv() []string {
	proxyURL := s.proxy.url()
	env := []string{
		"PATH=" + s.plat.path(),
		"HOME=" + s.home,
		"TMPDIR=" + filepath.Join(s.home, ".tmp"),
		"LANG=en_US.UTF-8",
		"ALCOVE_SANDBOX=1",
		"ALCOVE_BOT_ID=" + s.pol.BotID,
		"ALCOVE_CARD_ID=" + s.pol.CardID,
		"NO_PROXY=", "no_proxy=",
	}
	if s.pol.Worktree != "" {
		env = append(env, "ALCOVE_WORKTREE="+canonical(s.pol.Worktree))
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		env = append(env, k+"="+proxyURL)
	}
	for _, v := range s.secrets {
		env = append(env, v.env+"="+v.value)
	}
	return env
}

// loaderVar names variables the dynamic loader of the sandbox launcher or
// a process inside would act on.
func loaderVar(k string) bool {
	u := strings.ToUpper(k)
	return strings.HasPrefix(u, "LD_") || strings.HasPrefix(u, "DYLD_")
}

func isProxyVar(k string) bool {
	switch strings.ToUpper(k) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	return false
}

func (s *Sandbox) writablePath(p string) bool {
	for _, w := range s.writable {
		if p == w || strings.HasPrefix(p, w+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// capture keeps the tail of one stream and streams redacted chunks. It
// replaces secrets left to right, longest first, and holds back only a tail
// that could still grow into a secret, so a value split across writes is
// replaced whole and the held bytes stay shorter than the longest secret.
type capture struct {
	stream string
	s      *Sandbox
	on     func(string, []byte)
	mu     sync.Mutex
	hold   []byte
	keep   strings.Builder
	total  int // bytes emitted, after redaction
}

func newCapture(stream string, s *Sandbox, on func(string, []byte)) *capture {
	return &capture{stream: stream, s: s, on: on}
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hold = append(c.hold, p...)
	out, n := c.s.redactStream(c.hold, false)
	c.emit(out)
	c.hold = append(c.hold[:0], c.hold[n:]...)
	return len(p), nil
}

func (c *capture) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	out, _ := c.s.redactStream(c.hold, true)
	c.emit(out)
	c.hold = nil
}

// redactStream redacts raw up to the first position where the rest could
// still become a secret (none when final) and returns the text and how many
// bytes of raw it consumed.
func (s *Sandbox) redactStream(raw []byte, final bool) (string, int) {
	if len(s.secrets) == 0 {
		return string(raw), len(raw)
	}
	var b strings.Builder
	i := 0
scan:
	for i < len(raw) {
		for _, v := range s.secrets {
			rest := len(raw) - i
			if rest >= len(v.value) {
				if string(raw[i:i+len(v.value)]) == v.value {
					b.WriteString("«secret:" + v.name + "»")
					i += len(v.value)
					continue scan
				}
			} else if !final && v.value[:rest] == string(raw[i:]) {
				break scan
			}
		}
		b.WriteByte(raw[i])
		i++
	}
	return b.String(), i
}

func (c *capture) emit(text string) {
	if text == "" {
		return
	}
	if c.on != nil {
		c.on(c.stream, []byte(text))
	}
	c.total += len(text)
	c.keep.WriteString(text)
	if c.keep.Len() > 2*MaxOutput {
		t := c.keep.String()
		c.keep.Reset()
		c.keep.WriteString(t[len(t)-MaxOutput:])
	}
}

func (c *capture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return tail(c.keep.String(), MaxOutput)
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && s[0]&0xC0 == 0x80 {
		s = s[1:]
	}
	return s
}

// record is the sandbox's run log under <bot>/runs/, outside what the
// sandbox can see. Everything written is redacted.
type record struct {
	mu     sync.Mutex
	f      *os.File
	redact func(string) string
}

func openRecord(path string, redact func(string) string) (*record, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &record{f: f, redact: redact}, nil
}

func (r *record) write(v map[string]any) {
	for k, x := range v {
		v[k] = r.clean(x)
	}
	v["at"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	// Values were redacted before encoding, so JSON escapes cannot hide one.
	line := string(b)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		_, _ = r.f.WriteString(line + "\n")
	}
}

func (r *record) clean(x any) any {
	switch t := x.(type) {
	case string:
		return r.redact(t)
	case []string:
		out := make([]string, len(t))
		for i, v := range t {
			out[i] = r.redact(v)
		}
		return out
	}
	return x
}

func (r *record) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

// RecordPath is where the sandbox's run log is kept.
func (s *Sandbox) RecordPath() string {
	return filepath.Join(s.m.BotDir(s.pol.BotID), "runs", s.pol.CardID+"-"+s.status.ID+".jsonl")
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "sb-" + hex.EncodeToString(b[:])
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// canonical resolves symlinks; a path that does not exist yet resolves its
// parent instead.
func canonical(path string) string {
	path = filepath.Clean(path)
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	dir, base := filepath.Split(path)
	if r, err := filepath.EvalSymlinks(strings.TrimSuffix(dir, string(filepath.Separator))); err == nil {
		return filepath.Join(r, base)
	}
	return path
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d 小时", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d 分钟", d/time.Minute)
	case d >= time.Second && d%time.Second == 0:
		return fmt.Sprintf("%d 秒", d/time.Second)
	}
	return d.String()
}
