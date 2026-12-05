//go:build invariants_cex

package shell

// 反例测试（预期失败）：go test -tags invariants_cex ./internal/shell/ -run Cex -v

import (
	"bufio"
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// CEX-S1：每次刷新远端快照（NotifyStateChanged / RuntimeExit 都会触发）时，
// applyRemoteSnapshotLocked 把 v.approvals / v.questions 置空并为仍挂起的审批/提问重新
// attach，每次 attach 起一个等待 answer 的 goroutine；旧对象的 goroutine 永远等不到答案
// （审批没有 cancel 通道；提问的 cancel 也没被关闭）——goroutine 泄漏与刷新次数成正比。
// NotifyApprovalResolved 删除审批时同样不唤醒它的 goroutine。
// 期望：挂起 1 个审批 + 1 个提问时，等待 goroutine 恒为 2。
func TestCex_RemoteApprovalGoroutineLeakOnRefresh(t *testing.T) {
	s := &Shell{}
	snap := remoteSnap("w")
	snap.PendingApprovals = []mesh.PendingApproval{{WorkspaceID: "w", RuntimeID: "rt", Request: alrt.ApprovalRequest{RequestID: "ap-1"}}}
	snap.PendingQuestions = []mesh.PendingQuestion{{WorkspaceID: "w", RuntimeID: "rt", Request: alrt.QuestionRequest{RequestID: "q-1"}}}
	rc := &mesh.RemoteClient{DeviceID: "R"}
	s.applyRemoteSnapshotLocked(rc, snap)
	time.Sleep(20 * time.Millisecond)
	base := runtime.NumGoroutine()
	const refreshes = 200
	for i := 0; i < refreshes; i++ {
		s.applyRemoteSnapshotLocked(rc, snap) // 等价于收到一次 remote.stateChanged 后的刷新
	}
	time.Sleep(50 * time.Millisecond)
	if leaked := runtime.NumGoroutine() - base; leaked > 0 {
		t.Fatalf("%d goroutines leaked after %d snapshot refreshes with 1 pending approval + 1 pending question", leaked, refreshes)
	}
}

// ---------- CEX-S2：切换结果在连接断开后才生效，界面挂着一条已死的 activeClient ----------
// TLC 最短轨迹（invariants/proofs/alcove-mesh-app/DeviceSwitch.tla，ClientLiveWhenQuiet）：
//   切换 worker 的快照 RPC 返回 → 连接断开 → 断开闭包先入队（此时 activeID 还是本地，判定无关、什么也不做）
//   → 切换闭包入队并执行（gen 一致）→ activeClient = 已关闭的连接；
//   remoteBanner 只在 activeClient == nil 时显示“重连”，于是界面显示已连接但所有操作都失败。
// 真实代码复现：用可控的 Shell.Post 把切换 goroutine 卡在 “RPC 返回之后、s.post 之前”（合法调度），
// 在此期间断开连接，然后按 FIFO 执行 UI 队列。

type ctlPost struct {
	mu        sync.Mutex
	q         []func()
	hold      chan struct{}
	sawSwitch chan struct{}
	sawDrop   chan struct{}
	armed     atomic.Bool
	once1     sync.Once
	once2     sync.Once
}

func (p *ctlPost) Post(f func()) {
	buf := make([]byte, 8192)
	st := string(buf[:runtime.Stack(buf, false)])
	// 只拦截切换 goroutine 自己的结果闭包（Connect 内部的上线通知、refreshPeers 不拦）。
	if strings.Contains(st, "switchToDeviceLocked.func") && !strings.Contains(st, "OnMeshPeerConnected") && !strings.Contains(st, "refreshPeers") {
		p.once1.Do(func() { close(p.sawSwitch) })
		<-p.hold
	}
	if p.armed.Load() && strings.Contains(st, "OnMeshPeerConnected") {
		p.once2.Do(func() { close(p.sawDrop) })
	}
	p.mu.Lock()
	p.q = append(p.q, f)
	p.mu.Unlock()
}

func (p *ctlPost) drain() {
	for {
		p.mu.Lock()
		if len(p.q) == 0 {
			p.mu.Unlock()
			return
		}
		f := p.q[0]
		p.q = p.q[1:]
		p.mu.Unlock()
		f()
	}
}

type snapHost struct{}

func (snapHost) HandleRemoteRequest(_ context.Context, p mesh.TrustedPeer, method string, _ json.RawMessage) (any, error) {
	return remoteSnap("w1"), nil
}

func newMeshNode(t *testing.T, id, listen string) *mesh.Manager {
	t.Helper()
	_, k, _ := ed25519.GenerateKey(crand.Reader)
	dir := t.TempDir()
	m, err := mesh.NewManager(mesh.Config{
		Identity: &identity.Identity{ID: id, Device: id}, PrivateKey: k,
		PeersPath: filepath.Join(dir, "peers.json"), AuthPath: filepath.Join(dir, "auth.json"),
		ListenAddr: listen, AllowControl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Handler = snapHost{}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestCex_SwitchAppliesDeadClient(t *testing.T) {
	host := newMeshNode(t, "B", "127.0.0.1:0")
	local := newMeshNode(t, "A", "")
	code, _, err := host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rc0, err := local.PairWithCode(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	local.Disconnect("B")
	<-rc0.Done()

	p := &ctlPost{hold: make(chan struct{}), sawSwitch: make(chan struct{}), sawDrop: make(chan struct{})}
	s := &Shell{App: &app.App{Mesh: local}}
	s.Post = p.Post
	local.OnPeerConnected = s.OnMeshPeerConnected

	s.SwitchToDevice("B")
	select {
	case <-p.sawSwitch: // 快照已返回，goroutine 停在 s.post 前
	case <-time.After(10 * time.Second):
		t.Fatal("switch never completed its RPC")
	}
	p.armed.Store(true)
	local.Disconnect("B") // 连接断开（网络抖动 / 对端重启）
	select {
	case <-p.sawDrop:
	case <-time.After(5 * time.Second):
		t.Fatal("drop notification never posted")
	}
	close(p.hold)
	time.Sleep(50 * time.Millisecond)
	p.drain()

	s.mu.Lock()
	rc := s.remote.activeClient
	id := s.remote.activeID
	s.mu.Unlock()
	if id == "B" && rc != nil {
		dead := false
		select {
		case <-rc.Done():
			dead = true
		default:
		}
		if dead {
			err := rc.Call(context.Background(), mesh.MethodSnapshot, nil, nil)
			// 再次选择 B（或点“刷新”）：devices.go:187 / 864 因 activeClient != nil 不会重连。
			s.mu.Lock()
			s.switchToDeviceLocked("B")
			retry := s.remote.switching
			s.mu.Unlock()
			t.Fatalf("UI mirrors B with a dead activeClient; commands fail (%v); re-selecting B starts reconnect=%v", err, retry)
		}
	}
}

// ---------- CEX-S3：任务索引的标题丢失（go Put 与 go Rename 无序） ----------
// tasks.go:73 新任务 `go s.App.Tasks.Put(ws, meta)`（meta 无标题）与 tasks.go:121
// `go s.App.Tasks.Rename(ws, id, title)` 是两个互不等待的 goroutine。Rename 先跑时任务还不在
// 索引里（Rename 对未知任务什么也不做），随后 Put 写入无标题记录——标题永久丢失；
// 重启后侧栏显示无标题任务。现有测试 TestConversationFromRuntimeEvents（shell_test.go:201）
// 在 `go test ./...` 高负载下偶发 60s 超时正是这个原因。
// 期望：事件处理完、后台写盘结束后，持久化索引里的标题 = 内存里的标题。
// 复现：GOMAXPROCS=1 时 Go 调度器的 runnext 让后创建的 goroutine（Rename）先运行。
func TestCex_TaskTitleLostByUnorderedIndexWrites(t *testing.T) {
	// 用忙等 goroutine 制造调度压力（等价于 `go test ./...` 时多个包并行），重复回放同一轮事件。
	stop := make(chan struct{})
	defer close(stop)
	for i := 0; i < 4*runtime.NumCPU(); i++ {
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}
	for round := 1; round <= 120; round++ {
		var wg sync.WaitGroup
		var lost atomic.Int32
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if mem, l := replayTurn(t); len(l) == 1 && l[0].Title != mem {
					lost.Add(1)
				}
			}()
		}
		wg.Wait()
		if n := lost.Load(); n > 0 {
			t.Fatalf("round %d: %d/8 replays persisted an untitled task while the UI shows %q (Rename ran before Put)", round, n, "do it")
		}
	}
}

func replayTurn(t *testing.T) (string, []tasks.Task) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	const sid = "chat-0001"
	f, err := os.Open("../runtime/events/testdata/turn.txt")
	if err != nil {
		t.Error(err)
		return "", nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		method, params, _ := strings.Cut(sc.Text(), " ")
		params = strings.ReplaceAll(params, `"sessionId":"s1"`, `"sessionId":"`+sid+`"`)
		s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(params)})
	}
	// 等后台写盘结束：索引里出现任务且 UpdatedAt 不再变化。
	var l []tasks.Task
	for i := 0; i < 400; i++ {
		time.Sleep(5 * time.Millisecond)
		l, _ = s.App.Tasks.List("w1")
		if len(l) == 1 && l[0].Title != "" {
			break
		}
	}
	time.Sleep(50 * time.Millisecond)
	l, _ = s.App.Tasks.List("w1")
	s.mu.Lock()
	mem := v.tasks[sid].meta.Title
	s.mu.Unlock()
	return mem, l
}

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
