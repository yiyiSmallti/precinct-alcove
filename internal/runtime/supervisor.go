package runtime

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Crash is reported only after the old process's final notifications. Its
// replacement must go through App.OpenTaskRuntime again: the old launch spec
// contains expired bridge tokens, credentials and workspace policy.
type Crash struct {
	Cause error
	Delay time.Duration // zero pauses retries until an explicit start
	// Detail is how the process ended and the last it said, for the user.
	Detail string
}

func (e *Crash) Unwrap() error { return e.Cause }
func (e *Crash) Error() string {
	if e.Delay == 0 {
		detail := ""
		if e.Detail != "" {
			detail = "（最近一次：" + e.Detail + "）"
		}
		return "运行时在 5 分钟内意外退出 3 次，已暂停自动重启" + detail + "。请检查执行者安装和模型配置后重试"
	}
	if e.Detail != "" {
		return "运行时意外退出：" + e.Detail
	}
	return "运行时意外退出"
}

// exitDetail says how a process ended, and why as far as its stderr tells: a
// known cause first, else its last line.
func exitDetail(err error, stderr string) string {
	how := "退出码 0"
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		how = "退出码 " + strconv.Itoa(exit.ExitCode())
	case err != nil:
		how = strings.TrimPrefix(err.Error(), "signal: ")
	}
	why := knownCause(stderr)
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0 && why == ""; i-- {
		line := strings.TrimSpace(lines[i])
		// The last line of a Node crash is only its version.
		if line == "" || strings.HasPrefix(line, "Node.js v") || strings.HasPrefix(line, "at ") || strings.Trim(line, "{}") == "" {
			continue
		}
		if r := []rune(line); len(r) > 160 {
			line = string(r[:160]) + "…"
		}
		why = line
	}
	if why != "" {
		return how + "，" + why
	}
	return how
}

// SampleActivity says, by process ID, what the children of each runtime with
// a running turn have done so far: a value that stays the same means no
// progress. A process it could not look at is absent.
func (m *Manager) SampleActivity() map[string]string {
	m.mu.Lock()
	var ps []*Process
	for _, p := range m.procs {
		if p.Busy() {
			ps = append(ps, p)
		}
	}
	m.mu.Unlock()
	if len(ps) == 0 {
		return nil
	}
	return sampleProcesses(ps)
}

func (m *Manager) crashLocked(k Key, now time.Time, cause error) *Crash {
	if m.crashes == nil {
		m.crashes = make(map[Key][]time.Time)
	}
	for key, times := range m.crashes {
		if now.Sub(times[len(times)-1]) >= 5*time.Minute {
			delete(m.crashes, key)
		}
	}
	recent := m.crashes[k]
	for len(recent) > 0 && now.Sub(recent[0]) >= 5*time.Minute {
		recent = recent[1:]
	}
	recent = append(recent, now)
	if len(recent) >= 3 {
		delete(m.crashes, k)
		return &Crash{Cause: cause}
	}
	m.crashes[k] = recent
	return &Crash{Cause: cause, Delay: time.Second << (len(recent) - 1)}
}

// StopStalled claims just this incarnation. Never tear down a shared
// executor while a different session is working or submitting a prompt.
func (p *Process) StopStalled(session string) error {
	p.mu.Lock()
	if p.stopping || !p.busy[session] || len(p.busy) != 1 || p.prompting != 0 || p.held {
		p.mu.Unlock()
		return errors.New("运行时状态已变化或还有其他会话占用，请单独停止此回合")
	}
	p.stopping = true
	p.mu.Unlock()
	return p.shutdown(time.Second)
}

// LaunchError keeps the OS error for callers while distinguishing an absent
// working directory from an absent executable (both can return ENOENT).
type LaunchError struct {
	Hint  string
	Cause error
}

func (e *LaunchError) Error() string { return e.Hint + "（" + e.Cause.Error() + "）" }
func (e *LaunchError) Unwrap() error { return e.Cause }

func launchFailure(dir string, err error) error {
	hint := "无法启动运行时，请检查执行者安装和系统日志"
	info, statErr := os.Stat(dir)
	switch {
	case dir != "" && (os.IsNotExist(statErr) || statErr == nil && !info.IsDir()):
		hint = "工作目录已移动或删除，请恢复原目录或重新选择工作区"
	case errors.Is(err, os.ErrPermission) || os.IsPermission(statErr):
		hint = "无法执行运行时，请检查工作目录的访问权限和程序的执行权限"
	case errors.Is(err, os.ErrNotExist), errors.Is(err, exec.ErrNotFound):
		hint = "找不到运行时程序或解释器，请在设置里重新安装执行者"
	case errors.Is(err, syscall.ENOEXEC), strings.Contains(err.Error(), "bad CPU type"):
		hint = "运行时与系统架构不兼容，请安装适合这台设备的版本"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE), errors.Is(err, syscall.ENOMEM), errors.Is(err, syscall.EAGAIN):
		hint = "系统资源不足，请关闭空闲的执行者后重试"
	}
	return &LaunchError{hint, err}
}

func (e *NotReady) Hint() string {
	text := e.Cause + " " + e.Stderr
	if why := knownCause(text); why != "" {
		return why
	}
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "deadline exceeded"):
		return "运行时初始化超时，请检查安全软件是否拦截，稍后重试"
	case strings.Contains(low, "permission denied"), strings.Contains(low, "eacces"):
		return "运行时无法访问文件，请检查工作区和数据目录权限"
	}
	return "运行时初始化失败，请检查执行者版本和启动日志"
}

// knownCause recognizes what ends a runtime from its own words, "" when
// unknown. A refused file is not among them: a tool may have said so long
// before the end.
func knownCause(text string) string {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "module_not_found"), strings.Contains(low, "cannot find module"):
		return "运行时缺少依赖，请重新安装执行者或更新 Alcove"
	case strings.Contains(low, "enospc"):
		return "磁盘空间不足，请清理空间后重试"
	case strings.Contains(low, "heap out of memory"):
		return "运行时内存不足，请关闭其他任务后重试"
	}
	return ""
}
