package shell

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。
// 只覆盖设备切换状态与本地/远端视图隔离；UI 绘制代码不在范围内。

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func remoteSnap(wsIDs ...string) *mesh.Snapshot {
	snap := &mesh.Snapshot{Tasks: map[string][]tasks.Task{}}
	for _, id := range wsIDs {
		snap.Workspaces = append(snap.Workspaces, workspace.Workspace{ID: id, Name: id})
		snap.Tasks[id] = []tasks.Task{{ID: "chat-" + id}}
	}
	return snap
}

// INV-S1：本地 → 远端 A → 远端 B → 本地，本地视图（同一个 map 对象）原样恢复，
// 远端字段全部清空；远端期间 withLocalState 内看到的是本地视图，退出后恢复远端视图。
func TestInv_DeviceSwitchRestoresLocal(t *testing.T) {
	s := &Shell{}
	localViews := map[string]*wsView{"local-ws": {ws: workspace.Workspace{ID: "local-ws"}, tasks: map[string]*taskView{}}}
	localIndex := map[string][]tasks.Task{"local-ws": nil}
	s.views, s.index, s.curWS, s.page = localViews, localIndex, "local-ws", pageWS+"local-ws"

	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "A"}, remoteSnap("a1", "a2"))
	if s.remote.activeID != "A" || s.views["a1"] == nil || s.views["local-ws"] != nil {
		t.Fatal("remote A not mirrored / local leaked into remote views")
	}
	s.withLocalState(func() {
		if s.views["local-ws"] == nil || s.views["a1"] != nil {
			t.Fatal("withLocalState did not expose local views")
		}
	})
	if s.views["a1"] == nil {
		t.Fatal("remote views not restored after withLocalState")
	}
	s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "B"}, remoteSnap("b1"))
	if s.views["a1"] != nil || s.views["b1"] == nil {
		t.Fatal("A's views leaked into B")
	}
	s.restoreLocalLocked()
	if s.remote.activeID != "" || s.remote.activeClient != nil || s.remote.activeSnap != nil || s.remote.local != nil {
		t.Fatal("remote state not cleared")
	}
	if len(s.views) != 1 || s.views["local-ws"] != localViews["local-ws"] || s.curWS != "local-ws" {
		t.Fatal("local views not restored")
	}
}

// INV-S2：远端通知只作用于当前镜像的设备（deviceID 不符的通知被丢弃）——由
// OnMeshNotification 首行 `if s.remote.activeID != n.DeviceID { return }` 保证；
// 切换代数 switchGen 的正确性见 invariants/proofs/alcove-mesh-app/DeviceSwitch.tla。
