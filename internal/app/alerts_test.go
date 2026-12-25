package app

import (
	"encoding/json"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"testing"
	"time"
)

func TestTaskAlertIndex(t *testing.T) {
	a := &App{life: map[string]*lifecycle{"index": {key: alrt.Key{Kind: alrt.KindIndex}, started: time.UnixMilli(1000)}}}
	var delivered []string
	a.SetTaskAlertHandler(func(m mesh.TaskAlert) { delivered = append(delivered, m.Message) })
	send := func(raw string) {
		a.alertEvent("index", alrt.Event{Method: "session.event", Params: json.RawMessage(raw)})
	}
	send(`{"sessionId":"chat-a","event":{"type":"turn/end","seq":1,"time":999,"data":{"reason":{"kind":"completed"}}}}`)
	send(`{"sessionId":"child","event":{"type":"turn/end","seq":1,"time":1001,"data":{"reason":{"kind":"completed"}}}}`)
	for range 2 {
		send(`{"sessionId":"chat-a","event":{"type":"user/message","seq":2,"time":"1970-01-01T00:00:02.000Z","data":{"source":{"kind":"user"},"content":"private"}}}`)
	}
	send(`{"sessionId":"chat-a","event":{"type":"turn/end","seq":3,"time":3000,"data":{"reason":{"kind":"error"}}}}`)
	if len(delivered) != 2 || delivered[0] != "内置执行者：收到补充，接着处理。" || delivered[1] != "任务执行失败，打开任务查看原因" {
		t.Fatal(delivered)
	}
	history := a.RecentAlerts()
	if len(history) != 2 || history[0].Message != delivered[1] || history[0].ID == history[1].ID {
		t.Fatal(history)
	}
}
func TestTaskAlertHistory(t *testing.T) {
	a := &App{}
	for range 60 {
		a.alert("任务")
	}
	if len(a.RecentAlerts()) != 50 || taskTransition("running", "running") != "" || taskTransition("running", "waiting") == "" {
		t.Fatal("history or transition")
	}
}
