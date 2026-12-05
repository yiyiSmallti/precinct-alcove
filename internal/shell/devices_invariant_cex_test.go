//go:build invariants_cex

package shell

// 反例测试（预期失败）：go test -tags invariants_cex ./internal/shell/ -run Cex -v
//
// CEX-S3 已在 shell 里修复（任务索引写入改为按发出顺序串行执行，见 tasks.go 的 saveTask：创建、改名、时间戳共用按快照排序的 Put），
// 压力复现 TestCex_TaskTitleLostByUnorderedIndexWrites 已转正到 devices_invariant_fixed_test.go。
// 下面这个确定性形式直接按 “Rename 先于 Put” 的顺序调用 tasks.Store，测的是 Store 本身
// 能否容忍这种乱序；修复后 shell 不再产生这种顺序，而 Store（internal/core/tasks，
// 不在本区域）“Rename 对未知任务什么也不做”的语义未改，所以它仍然失败，保留在这里。

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// CEX-S3 的确定性形式：tasks.go:73 与 :121 两个 goroutine 之间没有任何先后约束，
// 下面按其中一种合法调度（Rename 先于 Put）依次调用真实的 tasks.Store 方法，参数与 shell 传的一致。
func TestCex_TaskTitleLostDeterministicSchedule(t *testing.T) {
	s, _ := newShell(t)
	meta := tasks.Task{ID: "chat-0001", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()} // 建任务时的 meta（无标题）
	_ = s.App.Tasks.Rename("w1", meta.ID, "do it")                                                // goroutine 2 先跑
	_ = s.App.Tasks.Put("w1", meta)                                                               // goroutine 1 后跑
	if l, _ := s.App.Tasks.List("w1"); len(l) != 1 || l[0].Title != "do it" {
		t.Fatalf("persisted %+v; title lost", l)
	}
}
