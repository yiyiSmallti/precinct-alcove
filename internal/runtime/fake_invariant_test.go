//go:build !windows

package runtime

// 不变量测试用的假运行时：测试二进制在 INV_FAKE_RT=1 时自己扮演 dsh-sdk-app，
// 讲换行分隔的 JSON-RPC（initialize / session/prompt / shutdown）。
// 行为由环境变量控制：
//   INV_PIDDIR            启动时在此目录写一个以 pid 命名的文件
//   INV_INIT_DELAY_MS     initialize 回应前等待
//   INV_PROMPT_DELAY_MS   session/prompt 回应前等待（请求并发处理）
//   INV_IGNORE_SHUTDOWN=1 收到 shutdown 不回应也不退出（只能被杀）
//   INV_BIG_LINE          initialize 回应之后再写一条这么多字节的通知
//   INV_CRASH_AFTER_MS    就绪后这么久自行以 3 退出
//   INV_CLOSE_STDOUT=1    initialize 回应之后关掉 stdout，进程继续运行（只读 stdin）

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
)

func TestMain(m *testing.M) {
	// The property tests (manager_prop_test.go) run their own fake runtime.
	if os.Getenv("ALCOVE_PROP_FAKE_RUNTIME") == "1" {
		propFakeRuntime()
		os.Exit(0)
	}
	if os.Getenv("INV_FAKE_RT") == "1" {
		fakeRuntime()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func envMS(k string) time.Duration {
	n, _ := strconv.Atoi(os.Getenv(k))
	return time.Duration(n) * time.Millisecond
}

func fakeRuntime() {
	if dir := os.Getenv("INV_PIDDIR"); dir != "" {
		os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), nil, 0o644)
	}
	var wmu sync.Mutex
	write := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		os.Stdout.Write(append(b, '\n'))
		wmu.Unlock()
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		switch m.Method {
		case "initialize":
			time.Sleep(envMS("INV_INIT_DELAY_MS"))
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"serverInfo": map[string]string{"name": "fake", "version": "0"}}})
			if n, _ := strconv.Atoi(os.Getenv("INV_BIG_LINE")); n > 0 {
				go func() {
					big := `{"jsonrpc":"2.0","method":"session.event","params":{"blob":"` + strings.Repeat("x", n) + `"}}`
					wmu.Lock()
					os.Stdout.Write([]byte(big + "\n"))
					wmu.Unlock()
				}()
			}
			if os.Getenv("INV_CLOSE_STDOUT") == "1" {
				wmu.Lock()
				os.Stdout.Close()
				wmu.Unlock()
			}
			if d := envMS("INV_CRASH_AFTER_MS"); d > 0 {
				go func() { time.Sleep(d); os.Exit(3) }()
			}
		case "shutdown":
			if os.Getenv("INV_IGNORE_SHUTDOWN") == "1" {
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
			os.Exit(0)
		case "session/prompt":
			id := m.ID
			go func() {
				time.Sleep(envMS("INV_PROMPT_DELAY_MS"))
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"messageId": "m1"}})
			}()
		default:
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
		}
	}
}

// invFake 返回启动假运行时的 LaunchSpec 与记录 pid 的目录。
func invFake(t *testing.T, env ...string) (LaunchSpec, string) {
	t.Helper()
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	os.Mkdir(pids, 0o755)
	return LaunchSpec{
		Profile:      "p",
		Cwd:          dir,
		Command:      os.Args[0],
		Args:         []string{"-test.run=^$"},
		Env:          append([]string{"INV_FAKE_RT=1", "INV_PIDDIR=" + pids, "GORACE=atexit_sleep_ms=0"}, env...),
		ReadyTimeout: 10 * time.Second,
		IdleTimeout:  -1,
	}, pids
}

func invManager() *Manager { return &Manager{CLI: &dsh.CLI{}} }

// startedPIDs lists every fake runtime started with this pid dir.
func startedPIDs(dir string) []string {
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// aliveNow reports whether pid is running right now (not gone, not a zombie).
func aliveNow(pid string) bool {
	stat, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return false
	}
	s := string(stat)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	return len(f) > 0 && f[0] != "Z"
}

func keyOf(spec LaunchSpec) Key {
	return Key{Profile: spec.Profile, Cwd: spec.Cwd, Kind: spec.Kind, Worktree: spec.Worktree}
}
