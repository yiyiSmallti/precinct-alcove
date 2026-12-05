package app

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/quick"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func invApp(t testing.TB) *App {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// INV-P1：truncateTitle 输出 ≤ 41 个 rune、不含 '\n'、对合法 UTF-8 输出合法 UTF-8、幂等（≤40 时）。
func TestInv_TruncateTitle(t *testing.T) {
	f := func(s string) bool {
		out := truncateTitle(s)
		n := utf8.RuneCountInString(out)
		if n > 41 || strings.Contains(out, "\n") {
			return false
		}
		if utf8.ValidString(s) && !utf8.ValidString(out) {
			return false
		}
		if n <= 40 && truncateTitle(out) != out {
			return false
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 5000}); err != nil {
		t.Fatal(err)
	}
}

// INV-P2：历史游标 historyKey 往返（工作区 id 为十六进制、任务 id 不含 '|' 以外的约束），
// 且 after 是严格全序（非自反、反对称、传递、完全）。
func TestInv_HistoryKeyRoundtripAndOrder(t *testing.T) {
	gen := func(r *rand.Rand) historyKey {
		ws := fmt.Sprintf("%012x", r.Uint64()&0xffffffffffff)
		task := []string{"chat-", "task-1a2b3c4d-", "x"}[r.IntN(3)] + fmt.Sprint(r.IntN(50))
		if r.IntN(4) == 0 {
			task += "|tail" // 任务 id 中的 '|' 也应往返（Cut 只切前两个）
		}
		at := time.Unix(int64(r.IntN(5)), int64(r.IntN(3))).UTC()
		return historyKey{at, ws, task}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 3000; i++ {
		k := gen(r)
		got, err := parseHistoryKey(k.String())
		if err != nil || !got.at.Equal(k.at) || got.ws != k.ws || got.task != k.task {
			t.Fatalf("roundtrip %v -> %v (%v)", k, got, err)
		}
		a, b, c := gen(r), gen(r), gen(r)
		if a.after(a) {
			t.Fatal("irreflexive")
		}
		if a.after(b) && b.after(a) {
			t.Fatal("antisymmetric")
		}
		if a.after(b) && b.after(c) && !a.after(c) {
			t.Fatal("transitive")
		}
		if a != b && !a.after(b) && !b.after(a) && !(a.at.Equal(b.at) && a.ws == b.ws && a.task == b.task) {
			t.Fatal("total")
		}
	}
	// 旧版游标（只有时间）解析为该时刻起点。
	k, err := parseHistoryKey("2020-01-02T03:04:05Z")
	if err != nil || k.ws != "" || k.task != "" {
		t.Fatal(k, err)
	}
}

// INV-P3：TaskSessionID 生成方产出总能通过消费方 pluginSessionID 校验（id 合法且 ≤111 字符时），
// 不同插件同 id 得到不同会话（4 字节标签，碰撞仅在 2^-32 量级）。
func TestInv_TaskSessionIDPassesConsumer(t *testing.T) {
	alphabet := "ABCabc0189._:-"
	r := rand.New(rand.NewPCG(3, 4))
	for i := 0; i < 5000; i++ {
		n := 1 + r.IntN(111)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteByte(alphabet[r.IntN(len(alphabet))])
		}
		id := b.String()
		sid := TaskSessionID("@org/plugin", id)
		if !pluginSessionID.MatchString(sid) {
			t.Fatalf("generated %q rejected by consumer", sid)
		}
		if TaskSessionID("@org/other", id) == sid {
			t.Fatal("two plugins share a session id")
		}
	}
	if pluginSessionID.MatchString(TaskSessionID("@p", strings.Repeat("a", 112))) {
		t.Fatal("over-long id accepted")
	}
}

// INV-P5：runtimeOwner（app/claims.go）——随机钩子结果序列下：
//
//	(a) 被 X 持有时，绝不返回 ""（个人凭据）或别的插件，除非 X 应答且不再声明；
//	(b) 返回的 owner 一定在本次 Claims 里且有 Providers 路由；
//	(c) 持有关系跨重启（重新从磁盘加载）不变。
func TestInv_RuntimeOwnerNeverFallsBack(t *testing.T) {
	plugins := []string{"org-a", "org-b"}
	for seed := uint64(0); seed < 40; seed++ {
		a := invApp(t)
		r := rand.New(rand.NewPCG(seed, 9))
		held := "" // 模型
		for step := 0; step < 60; step++ {
			if r.IntN(8) == 0 {
				a.claims = claims{} // 重启
			}
			h := sidecar.LaunchResult{Answered: map[string]bool{}, Claims: map[string]bool{}, Providers: map[string]sidecar.Provider{}, Failed: map[string]error{}}
			for _, p := range plugins {
				switch r.IntN(4) {
				case 0: // 未应答
				case 1:
					h.Failed[p] = fmt.Errorf("boom")
				case 2:
					h.Answered[p] = true
				case 3:
					h.Answered[p] = true
					h.Claims[p] = true
					if r.IntN(5) != 0 {
						h.Providers[p] = sidecar.Provider{Route: "r"}
					}
				}
			}
			owner, err := a.runtimeOwner("prof", "/cwd", h)
			if held != "" {
				if err == nil && owner != held && !(h.Answered[held] && !h.Claims[held]) {
					t.Fatalf("seed %d step %d: held by %s but returned %q", seed, step, held, owner)
				}
				if !h.Answered[held] && err == nil {
					t.Fatalf("seed %d step %d: holder %s unanswered yet started (%q)", seed, step, held, owner)
				}
			}
			if err == nil && owner != "" && (!h.Claims[owner] || h.Providers[owner].Route == "") {
				t.Fatalf("owner %s without claim/route", owner)
			}
			// 推进模型
			if held != "" && h.Answered[held] && !h.Claims[held] {
				held = ""
			}
			if held == "" && len(h.Claims) == 1 {
				for p := range h.Claims {
					held = p
				}
			}
			a.claims.mu.Lock()
			_ = a.claims.load()
			disk := a.claims.m["prof\x00/cwd"]
			a.claims.mu.Unlock()
			if disk != held {
				t.Fatalf("seed %d step %d: claims file %q vs model %q", seed, step, disk, held)
			}
		}
	}
}

var _ = mesh.RoleFull
