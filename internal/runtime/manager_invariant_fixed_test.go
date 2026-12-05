//go:build !windows

package runtime

// 原反例测试（CEX-RT-1/2/3），修复后转正：go test -race -run 'TestCex|TestInvDeadConnection' ./internal/runtime/

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// CEX-RT-1（TLC 轨迹 RuntimeManager_stop.cfg 的真实复现）：
// 第一个 Stop 拦下启动中的 Ensure 后，启动方先把 Key 从 m.starting 删掉、
// 再在锁外用最长 5 s 的 shutdown 停它。这段时间里 Key 既不在 starting
// 也不在 procs，第二个 Stop / StopAll 立即返回，进程却还在跑。
// 期望（manager.go Stop 的注释）："nothing for k is left running on return"。
func TestCexStopAllReturnsWhileStoppedStartStillRuns(t *testing.T) {
	spec, pids := invFake(t, "INV_INIT_DELAY_MS=300", "INV_IGNORE_SHUTDOWN=1")
	m := invManager()
	ensured := make(chan error, 1)
	go func() { _, err := m.Ensure(context.Background(), spec); ensured <- err }()
	time.Sleep(100 * time.Millisecond)
	go m.Stop(keyOf(spec)) // 第一个 Stop：设置 st.stopped 并等待
	// 等到启动完成、启动方正在停进程（INV_IGNORE_SHUTDOWN：最长 5 s）。修复前的标志是
	// 启动方已把 Key 移出 starting（Keys() 为空）；修复后 Key 留在 starting 直到进程退出，
	// 所以也以“initialize 已回应”（假运行时写 pid 文件后 300 ms 回应，取 400 ms）为准。
	var pid string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s := startedPIDs(pids); len(s) == 1 && aliveNow(s[0]) && (len(m.Keys()) == 0 || pastInit(pids, s[0], 400*time.Millisecond)) {
			pid = s[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid == "" {
		t.Skip("did not reach the window")
	}
	start := time.Now()
	m.StopAll() // 退出 / 策略关闭本地执行时调用
	took := time.Since(start)
	if aliveNow(pid) {
		t.Errorf("StopAll returned after %v while runtime pid %s is still running (Keys()=%v)", took, pid, m.Keys())
	}
	<-ensured
}

// CEX-RT-2（TLC 轨迹 RuntimeManager.cfg 的真实复现）：Ensure 复用已有进程时
// 不把这次使用算作活动，也不重置空闲计时器。空闲期快到时 Ensure 返回的进程
// 在调用方的第一个请求进行中被空闲退出关掉，请求得到 connection closed。
// 期望：Ensure 返回的进程至少能服务紧接着的请求（Ensure 应 touch 或检查剩余空闲时间）。
func TestCexEnsureReturnsRuntimeAboutToIdleExit(t *testing.T) {
	spec, _ := invFake(t, "INV_PROMPT_DELAY_MS=200")
	spec.IdleTimeout = 300 * time.Millisecond
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	p2, err := m.Ensure(context.Background(), spec) // 运行时还活着，被复用
	if err != nil {
		t.Fatal(err)
	}
	if p2 != p1 {
		t.Fatalf("expected reuse")
	}
	t0 := time.Now()
	_, err = p2.PromptText(context.Background(), "s1", "hello")
	t.Logf("prompt took %v idleExit=%v stopping=%v", time.Since(t0), p2.IdleExit(), p2.Stopping())
	if err != nil {
		t.Errorf("first request on the runtime Ensure just returned failed: %v (stopping=%v)", err, p2.Stopping())
	}
}

// CEX-RT-3：运行时 stdout 上出现一行超过 64 MiB 的消息时，jsonrpc.Serve 以
// bufio.ErrTooLong 结束，连接关闭；但 Process 只在进程退出时才算结束，
// 进程仍然活着（stdout 无人读、写阻塞），Manager.Ensure 继续把这个
// “连接已死”的进程返回给所有调用方，每个请求都立刻失败，直到空闲退出
// （若有会话处于 running 则永不）。
// 期望：连接结束即视为运行时结束（杀掉并驱逐），下一次 Ensure 拉起新进程。
func TestCexOversizeLineLeavesDeadConnectionRuntime(t *testing.T) {
	spec, pids := invFake(t, "INV_BIG_LINE=67108900")
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	// 修复后（CEX-JR-2）超长行被跳过、连接不再因此关闭；无论关没关，下面的断言都要成立。
	select {
	case <-p1.conn.Done():
	case <-time.After(3 * time.Second):
	}
	time.Sleep(500 * time.Millisecond)
	p2, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := p2.PromptText(context.Background(), "s1", "hi")
	select {
	case <-p1.Exited():
	default:
		if p2 == p1 && errors.Is(perr, jsonrpc.ErrClosed) {
			t.Errorf("Ensure keeps returning runtime %s whose JSON-RPC connection is closed (prompt err: %v, pids started: %v, process exited: no)", p1.ID, perr, startedPIDs(pids))
		}
	}
}

// pastInit reports whether the fake runtime pid wrote its pid file at least d ago.
func pastInit(dir, pid string, d time.Duration) bool {
	fi, err := os.Stat(filepath.Join(dir, pid))
	return err == nil && time.Since(fi.ModTime()) >= d
}

// INV-RT-7 的另一种触发（不依赖 jsonrpc 的行长上限）：运行时关掉 stdout 但进程不退出。
// 连接结束即视为运行时结束：下一次 Ensure 不返回它，旧进程在停止宽限内被结束，新进程能服务请求。
func TestInvDeadConnectionRuntimeReplaced(t *testing.T) {
	spec, pids := invFake(t, "INV_CLOSE_STDOUT=1")
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p1.conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("connection did not end after the runtime closed stdout")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*DefaultStopGrace)
	defer cancel()
	p2, err := m.Ensure(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if p2 == p1 {
		t.Fatalf("Ensure returned runtime %s whose connection has ended", p1.ID)
	}
	select {
	case <-p1.Exited():
	default:
		t.Fatalf("runtime %s with an ended connection is still running", p1.ID)
	}
	if len(startedPIDs(pids)) != 2 {
		t.Fatalf("pids: %v", startedPIDs(pids))
	}
	// 新进程同样会关 stdout，所以这里只检查它不是旧的那个。
}
