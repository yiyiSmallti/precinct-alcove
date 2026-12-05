package update

import (
	"os"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// INV-UPD-1（穷举证明）：mygo 的版本比较 Compare（Alcove 用它决定“有更新”）是全预序：
// 对任意 a、b 有 sign(C(a,b)) = -sign(C(b,a))，且传递。
// 证明方法：在字母表 {0,1,9,a,.,-,+,v} 上长度 ≤ L 的全部字符串 S（L=5 时 37449 个）上，
// 按 C 排序，再检查所有 |S|² 对：C(s_i, s_j) 恰等于由排序位次导出的值
// （同一等价类为 0，位次小者为 -1）。若全部成立，C 在 S 上就是该排序诱导的全预序
// （自反、完全、传递、反对称一致）。这是对完整有限域的穷举，而非抽样。
// 字母表覆盖了 Compare 的全部分支：v 前缀、+ 构建元数据、- 预发布、. 分段、
// 空段、数字段（含前导零、多位数）、单词段、数字与单词混合。
// 默认 L=4（4681 个，约 2 千万对，数秒）；INV_COMPARE_LEN=5 做完整证明（约 14 亿对）。
func TestInvCompareIsTotalPreorder(t *testing.T) {
	L := 4
	if s := os.Getenv("INV_COMPARE_LEN"); s != "" {
		L, _ = strconv.Atoi(s)
	}
	alpha := []byte("019a.-+v")
	all := []string{""}
	frontier := []string{""}
	for l := 1; l <= L; l++ {
		var next []string
		for _, p := range frontier {
			for _, c := range alpha {
				next = append(next, p+string(c))
			}
		}
		all = append(all, next...)
		frontier = next
	}
	sort.SliceStable(all, func(i, j int) bool { return mygoCompare(all[i], all[j]) < 0 })
	rank := make([]int, len(all))
	for i := 1; i < len(all); i++ {
		rank[i] = rank[i-1]
		if mygoCompare(all[i-1], all[i]) != 0 {
			rank[i]++
		}
	}
	var bad atomic.Int64
	var once sync.Once
	var wg sync.WaitGroup
	workers := runtime.NumCPU()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; i < len(all); i += workers {
				for j := range all {
					want := 0
					if rank[i] < rank[j] {
						want = -1
					} else if rank[i] > rank[j] {
						want = 1
					}
					got := mygoCompare(all[i], all[j])
					if got > 0 {
						got = 1
					} else if got < 0 {
						got = -1
					}
					if got != want {
						bad.Add(1)
						once.Do(func() { t.Errorf("Compare(%q, %q) = %d, order says %d", all[i], all[j], got, want) })
					}
				}
			}
		}(w)
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d inconsistent pairs", bad.Load())
	}
	t.Logf("L=%d: %d strings, %d classes, %d pairs checked", L, len(all), rank[len(all)-1]+1, len(all)*len(all))
}

// INV-UPD-2：Compare 与语义化版本一致的基本点（numbers numerically, a pre-release before its release）。
func TestInvCompareSemverBasics(t *testing.T) {
	lt := [][2]string{{"1.9.0", "1.10.0"}, {"1.0.0-rc.1", "1.0.0"}, {"1.0.0-alpha", "1.0.0-beta"}, {"1.0.0-2", "1.0.0-10"}, {"1.0.0-1", "1.0.0-a"}, {"0.9.9", "v1.0.0"}}
	for _, p := range lt {
		if mygoCompare(p[0], p[1]) >= 0 || mygoCompare(p[1], p[0]) <= 0 {
			t.Errorf("%s should be before %s", p[0], p[1])
		}
	}
	if mygoCompare("1.0.0+a", "1.0.0+b") != 0 {
		t.Error("build metadata should not order")
	}
}
