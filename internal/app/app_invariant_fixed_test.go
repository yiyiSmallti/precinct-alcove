package app

// 已修复的反例测试（原 *_invariant_cex_test.go，带 invariants_cex 标签；修复后转为普通测试）。
// 断言的是不变量本身，见 invariants/alcove-mesh-app.md。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// CEX-P1：远程审批“先答者胜”的隐式约定——并发/先后多次 AnswerApproval 应恰好一次返回成功
// （代码里有“审批请求已被处理”的错误分支说明这是意图）。实际：answer 通道容量 1，Approve
// 取走第一个答案后、defer 删除 map 项之前，第二个 AnswerApproval 仍能写入空通道并返回 nil，
// 它的答案被静默丢弃，但调用方（另一台控制端）收到 {"ok":true}。
// 期望：wins == 1。复现：通常第 1–3 轮即出现。
func TestCex_RemoteBrokerDoubleAnswerAccepted(t *testing.T) {
	a := invApp(t)
	for round := 0; round < 5000; round++ {
		b := newRemoteBroker(a, nil)
		reqID := fmt.Sprintf("req-%d", round)
		res := make(chan string, 1)
		go func() {
			out, _ := b.Approve(t.Context(), "rt", alrt.ApprovalRequest{RequestID: reqID})
			res <- out
		}()
		for {
			b.mu.Lock()
			_, ok := b.approvals[reqID]
			b.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(time.Millisecond)
		}
		var wins atomic.Int32
		var winner atomic.Value
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				o := fmt.Sprintf("o%d", i)
				// 每个控制端在请求结束前反复尝试（模拟多端各自点击/重试）。
				for {
					err := b.AnswerApproval(reqID, o)
					if err == nil {
						wins.Add(1)
						winner.Store(o)
						return
					}
					if strings.Contains(err.Error(), "已结束或不存在") {
						return
					}
				}
			}(i)
		}
		wg.Wait()
		got := <-res
		if wins.Load() != 1 {
			t.Fatalf("round %d: %d controllers were told their answer was accepted; Approve used %q", round, wins.Load(), got)
		}
		if b.AnswerApproval(reqID, "late") == nil {
			t.Fatal("answer accepted after resolution")
		}
	}
}

// CEX-P2：claims.load 在读/解析失败时已把 c.m 置为空 map 再返回错误；下一次调用看到 c.m != nil
// 直接跳过加载，于是“被组织插件持有的运行时”在持有者未应答时回落到个人凭据。
// 文件头注释明确要求：持有者不可询问时宁可不启动，也不能回落到个人凭据。
// 触发：claims 文件损坏（无 fsync 的 rename 断电后可能为空）、或一次瞬时读错误（Windows 杀软占用）。
func TestCex_ClaimsFailOpenAfterLoadError(t *testing.T) {
	a := invApp(t)
	path := filepath.Join(a.cfg.DataDir, "runtime-claims.json")
	// 先正常建立持有关系：org-a 声明了 prof@/cwd。
	claim := sidecar.LaunchResult{Answered: map[string]bool{"org-a": true}, Claims: map[string]bool{"org-a": true},
		Providers: map[string]sidecar.Provider{"org-a": {Route: "gw"}}}
	if o, err := a.runtimeOwner("prof", "/cwd", claim); err != nil || o != "org-a" {
		t.Fatal(o, err)
	}
	// 重启 + 文件被截断。
	a.claims = claims{}
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	orgDown := sidecar.LaunchResult{Answered: map[string]bool{}, Claims: map[string]bool{}, Failed: map[string]error{}}
	_, err1 := a.runtimeOwner("prof", "/cwd", orgDown) // 第一次：报错（正确）
	owner, err2 := a.runtimeOwner("prof", "/cwd", orgDown)
	if err1 != nil && err2 == nil && owner == "" {
		t.Fatalf("after a failed load the claimed runtime falls back to the personal credential: first=%v second=(owner %q, err %v)", err1, owner, err2)
	}
}

// CEX-P3：Snapshot 注释称“敏感机密永不包含”，但 Settings.NetworkProxy.URL 允许带
// userinfo（netproxy.validateURL 不拒绝 http://user:pass@host:port），BuildSnapshot 原样
// 序列化 settings 发给任何已配对对端，包括只读对端。
func TestCex_SnapshotLeaksProxyPasswordToReadOnlyPeer(t *testing.T) {
	a := invApp(t)
	st, _ := a.Settings()
	st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: "http://corpuser:S3cr3t-Pa55@proxy.corp:8080"}
	if err := a.SaveSettings(st); err != nil {
		t.Skipf("proxy credentials refused (fixed?): %v", err)
	}
	snap, err := a.BuildSnapshot(mesh.RoleReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(snap)
	if strings.Contains(string(b), "S3cr3t-Pa55") {
		t.Fatalf("read-only peer snapshot contains proxy password: %s", snap.Settings)
	}
}

var (
	_ = fmt.Sprint
	_ = sync.Mutex{}
	_ atomic.Int32
	_ = time.Second
	_ alrt.ApprovalRequest
)

// ---------- 修复后的补充回归测试 ----------

// 修复 CEX-P3 后，完全控制的对端拿到的是脱敏的代理 URL；它把设置原样存回时口令不丢，
// 改成新的代理 URL（含新口令）时按新的保存。
func TestFix_RemoteSettingsSaveKeepsRedactedProxyPassword(t *testing.T) {
	a := invApp(t)
	st, _ := a.Settings()
	st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: "http://corpuser:S3cr3t-Pa55@proxy.corp:8080"}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snap.Settings), "S3cr3t-Pa55") {
		t.Fatalf("full peer snapshot contains proxy password: %s", snap.Settings)
	}
	peer := mesh.TrustedPeer{DeviceID: "p", Role: mesh.RoleFull}
	if _, err := a.HandleRemoteRequest(t.Context(), peer, mesh.MethodSettingsSave, snap.Settings); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Settings(); got.NetworkProxy.URL != "http://corpuser:S3cr3t-Pa55@proxy.corp:8080" {
		t.Fatalf("round trip through a remote device lost the proxy password: %q", got.NetworkProxy.URL)
	}
	var edited Settings
	_ = json.Unmarshal(snap.Settings, &edited)
	edited.NetworkProxy.URL = "http://other:n3w@proxy2.corp:8080"
	raw, _ := json.Marshal(edited)
	if _, err := a.HandleRemoteRequest(t.Context(), peer, mesh.MethodSettingsSave, raw); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Settings(); got.NetworkProxy.URL != "http://other:n3w@proxy2.corp:8080" {
		t.Fatalf("new proxy URL from remote not saved: %q", got.NetworkProxy.URL)
	}
}
