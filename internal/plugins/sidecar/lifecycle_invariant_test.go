//go:build !windows

package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// INV-SC-1：Start 后 Stop：状态 stopped，PID 为 0，进程已退出。
func TestInvSidecarStartStop(t *testing.T) {
	m := fakeManager("inv-a")
	if err := m.Start(context.Background(), fakeSpec("inv-a")); err != nil {
		t.Fatal(err)
	}
	st, _ := m.Status("inv-a")
	if st.State != Running {
		t.Fatalf("state %s", st.State)
	}
	pid := m.PID("inv-a")
	m.Stop(context.Background(), "inv-a")
	st, _ = m.Status("inv-a")
	if st.State != Stopped || m.PID("inv-a") != 0 {
		t.Fatalf("after Stop: state %s pid %d", st.State, m.PID("inv-a"))
	}
	if pid == 0 {
		t.Fatal("no pid while running")
	}
}

// INV-SC-2：崩溃限流：MaxCrashes 次崩溃后停在 crashed，不再自动重启。
func TestInvSidecarCrashLimit(t *testing.T) {
	m := fakeManager("inv-b", "INV_SC_EXIT_AFTER_MS=30")
	m.MaxCrashes = 3
	m.Start(context.Background(), fakeSpec("inv-b"))
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st, _ := m.Status("inv-b"); st.State == Crashed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := m.Status("inv-b")
	if st.State != Crashed || st.Crashes != 3 {
		t.Fatalf("state %s crashes %d", st.State, st.Crashes)
	}
	time.Sleep(200 * time.Millisecond)
	if st2, _ := m.Status("inv-b"); st2.State != Crashed || m.PID("inv-b") != 0 {
		t.Fatalf("restarted after the crash limit: %s pid %d", st2.State, m.PID("inv-b"))
	}
}

// INV-SC-3：能力白名单：methodCaps 里的每个方法，未授予对应能力时一律 CodeNotGranted，
// 不会进入任何服务（Services 全部为 nil 也必须先被能力检查拦下）。
func TestInvMethodCapsGate(t *testing.T) {
	for method, c := range methodCaps {
		p := &plugin{m: &Manager{}, name: "x", caps: map[string]bool{}}
		// 授予除 c 以外的所有已知能力
		for other := range methodCapsSet() {
			if other != c {
				p.caps[other] = true
			}
		}
		_, err := (&api{p: p}).Request(context.Background(), method, json.RawMessage(`{}`))
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != CodeNotGranted {
			t.Errorf("%s without %s: err = %v", method, c, err)
		}
	}
}

func methodCapsSet() map[string]bool {
	out := map[string]bool{}
	for _, c := range methodCaps {
		out[c] = true
	}
	for _, c := range contributionCaps {
		out[c] = true
	}
	out["policy_write"] = true
	return out
}

// INV-SC-4：UI 贡献只能注册到授予了对应能力的类型。
func TestInvContributionCapsGate(t *testing.T) {
	for typ, c := range contributionCaps {
		p := &plugin{m: &Manager{}, name: "x", caps: map[string]bool{}}
		for other := range methodCapsSet() {
			if other != c {
				p.caps[other] = true
			}
		}
		err := p.register(json.RawMessage(`{"id":"i","type":"` + typ + `"}`))
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != CodeNotGranted {
			t.Errorf("%s without %s: err = %v", typ, c, err)
		}
	}
}

// INV-SC-5：设置命名空间：插件只能用自己名下（name 与 name/...）和策略（只读，写需 policy_write）；
// 任意两个不同插件名可用的命名空间（除 policy）不相交。随机属性测试；Z3 证明见
// invariants/proofs/alcove-core/settings_ns_z3.py。
func TestInvSettingsNamespaceIsolation(t *testing.T) {
	names := []string{"a", "ab", "a.b", "policy", "@s/a", "@s/ab", "@a/b", "a-b", "@policy/x"}
	nsGen := func(r *rand.Rand) string {
		parts := []string{"a", "b", "s", "@s", "@a", "policy", "/", ".", "-", "x", "ab"}
		var sb strings.Builder
		for i := r.Intn(5); i >= 0; i-- {
			sb.WriteString(parts[r.Intn(len(parts))])
		}
		return sb.String()
	}
	f := func(seed int64) bool {
		r := rand.New(rand.NewSource(seed))
		ns := nsGen(r)
		owners := 0
		for _, n := range names {
			p := &plugin{name: n, caps: map[string]bool{}}
			if p.mayUse(ns, true) == nil {
				owners++
				if !(ns == n || strings.HasPrefix(ns, n+"/")) {
					t.Logf("%q may write %q", n, ns)
					return false
				}
			}
		}
		return owners <= 1
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 20000}); err != nil {
		t.Fatal(err)
	}
}
