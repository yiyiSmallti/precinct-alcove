//go:build !windows

package sidecar

// 原反例测试（CEX-SC-1/2/3），修复后转正：go test -race -run TestCex ./internal/plugins/sidecar/

import (
	"context"
	"os"
	"testing"
	"time"
)

// CEX-SC-1 / CEX-SC-2 的窗口只有几条指令宽：Start 解锁后到 launch 的 setState(Starting)
// 加锁之间、launch 判定解锁后到 setState(Running) 之间。并发压测 30 万次未撞上，
// 因此用 gdb 固定调度复现（见文件末尾的 *Sched 测试与 invariants/proofs/alcove-core/gdb/）。
// 修复后：Starting 按代号在锁内设置（Stop 之后不再设置），Running 与判定在同一把锁内设置。

// CEX-SC-3：running() 在不持 p.mu 的情况下读 p.spec.Name 排序，
// 而 Start 在 p.mu 下整体写 p.spec。-race 下报数据竞争。
func TestCexSidecarSpecRace(t *testing.T) {
	m := &Manager{MaxCrashes: 1, Backoff: time.Hour}
	spec := Spec{Name: "r", Exe: "/nonexistent/inv-sidecar", Dir: "/"}
	m.Start(context.Background(), spec) // 失败 → crashed，可以再次 Start
	m.Start(context.Background(), Spec{Name: "q", Exe: "/nonexistent/inv-sidecar", Dir: "/"})
	done := make(chan struct{})
	go func() {
		for i := 0; i < 2000; i++ {
			m.Start(context.Background(), spec)
		}
		close(done)
	}()
	for {
		select {
		case <-done:
			return
		default:
			m.InboxInput(context.Background(), "r", "id", "x", time.Now())
		}
	}
}

// CEX-SC-1 的固定调度版：在 gdb non-stop 模式下把 Start 的 goroutine 冻结在
// launch 设置 Starting 之前（修复后 manager.go:205），其间跑完 Stop，再放行。
// 运行：invariants/proofs/alcove-core/gdb/run.sh stuck_starting
func TestCexSidecarStuckStartingSched(t *testing.T) {
	if os.Getenv("INV_GDB") != "1" {
		t.Skip("needs the gdb schedule: invariants/proofs/alcove-core/gdb/run.sh stuck_starting")
	}
	m := &Manager{MaxCrashes: 1, Backoff: time.Hour}
	spec := Spec{Name: "g", Exe: "", Dir: "/"}
	m.Start(context.Background(), spec) // 断点第 1 次命中被忽略；spawn 失败 → crashed
	done := make(chan struct{})
	go func() { m.Start(context.Background(), spec); close(done) }() // 第 2 次命中：被冻结
	time.Sleep(300 * time.Millisecond)
	m.Stop(context.Background(), "g")
	<-done
	if st, _ := m.Status("g"); st.State == Starting {
		err := m.Start(context.Background(), spec)
		t.Fatalf("no start in progress, Stop returned, yet state is %q; a new Start says: %v", st.State, err)
	}
}

// CEX-SC-2 的固定调度版：修复前冻结在 manager.go:235（判定成功并解锁之后、setState(Running) 之前）；
// 修复后 Running 在判定的锁内设置，冻结点取解锁之后最近的一行（manager.go:243，通知 OnState 之前）。
// 运行：invariants/proofs/alcove-core/gdb/run.sh running_after_stop
func TestCexSidecarRunningAfterStopSched(t *testing.T) {
	if os.Getenv("INV_GDB") != "1" {
		t.Skip("needs the gdb schedule: invariants/proofs/alcove-core/gdb/run.sh running_after_stop")
	}
	name := "inv-g"
	m := fakeManager(name)
	done := make(chan struct{})
	go func() { m.Start(context.Background(), fakeSpec(name)); close(done) }()
	time.Sleep(1500 * time.Millisecond) // 握手完成，launch 被冻结在 setState(Running) 前
	m.Stop(context.Background(), name)
	<-done
	st, _ := m.Status(name)
	if st.State == Running && m.PID(name) == 0 {
		t.Fatalf("Stop returned and killed the sidecar, yet state is %q with pid %d", st.State, m.PID(name))
	}
}
