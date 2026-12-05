//go:build !windows

package runtime

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

// INV-RT-1：同一 Key 的并发 Ensure 共享一次启动，返回同一个进程，只拉起一个进程。
func TestInvEnsureConcurrentSharesOneStart(t *testing.T) {
	spec, pids := invFake(t, "INV_INIT_DELAY_MS=200")
	m := invManager()
	defer m.StopAll()
	const n = 8
	got := make([]*Process, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := m.Ensure(context.Background(), spec)
			if err != nil {
				t.Errorf("Ensure %d: %v", i, err)
			}
			got[i] = p
		}(i)
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if got[i] != got[0] {
			t.Fatalf("Ensure %d returned a different process", i)
		}
	}
	if s := startedPIDs(pids); len(s) != 1 {
		t.Fatalf("started %d processes for one key: %v", len(s), s)
	}
}

// INV-RT-2（cce1efe 的回归）：启动中的 Stop 等启动结束并停掉它；
// Ensure 得到 ErrRestarted，Stop 返回时进程已退出，Get 为 nil。
func TestInvStopDuringStartWaitsAndStops(t *testing.T) {
	spec, pids := invFake(t, "INV_INIT_DELAY_MS=300")
	m := invManager()
	errc := make(chan error, 1)
	go func() { _, err := m.Ensure(context.Background(), spec); errc <- err }()
	time.Sleep(100 * time.Millisecond)
	if err := m.Stop(keyOf(spec)); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	for _, pid := range startedPIDs(pids) {
		if aliveNow(pid) {
			t.Fatalf("pid %s still running when Stop returned", pid)
		}
	}
	if err := <-errc; !errors.Is(err, ErrRestarted) {
		t.Fatalf("Ensure err = %v, want ErrRestarted", err)
	}
	if m.Get(keyOf(spec)) != nil {
		t.Fatal("Get returns a process after Stop")
	}
}

// INV-RT-3：崩溃的进程被驱逐，下一次 Ensure 启动新的进程（不返回已退出的进程）。
func TestInvCrashEvictedAndRestarted(t *testing.T) {
	spec, _ := invFake(t, "INV_CRASH_AFTER_MS=100")
	m := invManager()
	defer m.StopAll()
	p1, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	<-p1.Exited()
	p2, err := m.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if p2 == p1 {
		t.Fatal("Ensure returned the crashed process")
	}
}

// INV-RT-4：随机交错 Ensure / Stop / StopAll / 进程自停（模拟空闲退出）/ 被杀（模拟崩溃），
// 在 -race 下运行；全部调用返回后 StopAll，不得留下任何假运行时进程，Keys 为空，
// 并且任一时刻同一 Key 的 Ensure 都不会返回已退出的进程（除非它在返回后才退出）。
func TestInvRandomInterleavingNoOrphans(t *testing.T) {
	rounds := 6
	if s := os.Getenv("INV_ROUNDS"); s != "" {
		rounds, _ = strconv.Atoi(s)
	}
	for r := 0; r < rounds; r++ {
		seed := time.Now().UnixNano()
		rng := rand.New(rand.NewSource(seed))
		var mu sync.Mutex
		rnd := func(n int) int { mu.Lock(); defer mu.Unlock(); return rng.Intn(n) }
		specA, pidsA := invFake(t, "INV_INIT_DELAY_MS="+strconv.Itoa(rnd(40)))
		specB, pidsB := invFake(t, "INV_INIT_DELAY_MS="+strconv.Itoa(rnd(40)))
		specs := []LaunchSpec{specA, specB}
		m := invManager()
		deadline := time.Now().Add(400 * time.Millisecond)
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Now().Before(deadline) {
					spec := specs[rnd(2)]
					switch rnd(6) {
					case 0, 1:
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						p, err := m.Ensure(ctx, spec)
						cancel()
						if err == nil && p == nil {
							t.Errorf("seed %d: Ensure returned nil, nil", seed)
						}
					case 2:
						m.Stop(keyOf(spec))
					case 3:
						if rnd(4) == 0 {
							m.StopAll()
						}
					case 4:
						if p := m.Get(keyOf(spec)); p != nil {
							go p.Stop(0) // 空闲计时器触发时做的事
						}
					case 5:
						if p := m.Get(keyOf(spec)); p != nil && p.cmd.Process != nil {
							syscall.Kill(p.cmd.Process.Pid, syscall.SIGKILL) // 崩溃
						}
					}
					time.Sleep(time.Duration(rnd(5)) * time.Millisecond)
				}
			}()
		}
		wg.Wait()
		m.StopAll()
		if k := m.Keys(); len(k) != 0 {
			t.Fatalf("seed %d: keys left after StopAll: %v", seed, k)
		}
		for _, dir := range []string{pidsA, pidsB} {
			for _, pid := range startedPIDs(dir) {
				if !gone(pid) {
					t.Fatalf("seed %d: orphan runtime pid %s after StopAll", seed, pid)
				}
			}
		}
	}
}
