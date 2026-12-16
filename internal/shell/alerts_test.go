package shell

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestTaskAlertDeviceAndDuplicate(t *testing.T) {
	s := &Shell{}
	s.remote.activeID = "desk"
	n := mesh.RemoteNotification{DeviceID: "other", Method: mesh.NotifyTaskAlert, Params: json.RawMessage(`{"id":"a","at":1,"message":"已收到任务"}`)}
	s.OnMeshNotification(n)
	if s.taskAlert.Message != "" {
		t.Fatal("inactive device")
	}
	n.DeviceID = "desk"
	s.OnMeshNotification(n)
	s.OnMeshNotification(n)
	if s.taskAlert.Message != "已收到任务" || len(s.remote.alerts) != 1 || s.alertVersion != 1 {
		t.Fatal(s.taskAlert, s.remote.alerts)
	}
}
