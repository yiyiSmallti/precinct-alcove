package app

import (
	"strings"
	"testing"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestTaskNote(t *testing.T) {
	r := newOrchRig(t)
	sid := r.coordinator()
	got := r.ok(sid, "task note 接口改完了", "stage", "测试")
	if got["task"] != sid || got["note"] != "接口改完了" || got["stage"] != "测试" {
		t.Fatal(got)
	}
	if p, ok := r.a.TaskProgress(r.w.ID, sid); !ok || p.Note != "接口改完了" || p.Stage != "测试" || p.At.IsZero() {
		t.Fatal(p, ok)
	}
	// A newer line replaces it.
	r.ok(sid, "task note 在补测试")
	if p, _ := r.a.TaskProgress(r.w.ID, sid); p.Note != "在补测试" || p.Stage != "" {
		t.Fatal(p)
	}
	r.refused("invalid_argument", sid, "task note")
	r.refused("invalid_argument", sid, "task note "+strings.Repeat("字", maxProgress+1))
	r.refused("invalid_argument", sid, "task note 好", "stage", strings.Repeat("段", maxProgressStage+1))
	r.ok(sid, "task note "+strings.Repeat("字", maxProgress))
	// Nothing says which task it is.
	r.refused("task_unknown", "", "task note 好")
	// --from names it.
	r.ok("", "task note 从外面写的", "from", "session:"+sid)
	if p, _ := r.a.TaskProgress(r.w.ID, sid); p.Note != "从外面写的" {
		t.Fatal(p)
	}
	// It is kept across a restart.
	r.a.Close()
	r.open()
	if p, ok := r.a.TaskProgress(r.w.ID, sid); !ok || p.Note != "从外面写的" {
		t.Fatal("lost on restart:", p, ok)
	}
}

// The line stays after its turn and goes when the next turn starts.
func TestTaskNoteLastsTheTurn(t *testing.T) {
	r := newOrchRig(t)
	sid := r.coordinator()
	r.term.set(sid, "running")
	r.ok(sid, "task note 在跑测试")
	r.later(time.Minute)
	if _, ok := r.a.TaskProgress(r.w.ID, sid); !ok {
		t.Fatal("gone while its turn runs")
	}
	r.term.set(sid, "idle")
	r.later(time.Minute)
	if _, ok := r.a.TaskProgress(r.w.ID, sid); !ok {
		t.Fatal("gone when the turn ended")
	}
	r.term.set(sid, "running")
	r.step()
	if p, ok := r.a.TaskProgress(r.w.ID, sid); ok {
		t.Fatal("kept into the next turn:", p)
	}
	// A line written right as the turn began is that turn's.
	r.term.set(sid, "idle")
	r.ok(sid, "task note 刚开始")
	r.step()
	r.term.set(sid, "running")
	r.step()
	if _, ok := r.a.TaskProgress(r.w.ID, sid); !ok {
		t.Fatal("a fresh line went with its own turn")
	}
}

// A worker's line is its task's note for the coordinator too.
func TestTaskNoteOfWorker(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	d := r.start(lead, "spec", "补测试", "keep-open", "true")
	sid, task := d["session"].(string), d["task"].(string)
	r.ok(sid, "task note 写完一半", "stage", "测试")
	if p, ok := r.a.TaskProgress(r.w.ID, sid); !ok || p.Note != "写完一半" {
		t.Fatal(p, ok)
	}
	for _, it := range r.ok(lead, "orchestration task-list")["tasks"].([]any) {
		if it := it.(map[string]any); it["id"] == task && !strings.Contains(it["note"].(string), "写完一半") {
			t.Fatal(it)
		}
	}
}

func TestOrchestrationCoordinatorDenies(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	d := r.start(lead, "spec", "要权限的活", "keep-open", "true")
	id, sid := d["id"].(string), d["session"].(string)
	ch, done := r.a.TrackExternalApproval(r.w.ID, "terminal:"+sid, alrt.ApprovalRequest{RequestID: "ask-1", SessionID: sid, ToolName: "Bash", Reason: "git push"})
	defer done()
	flags := []string{"dispatch", id, "request", "ask-1", "reason", "不要推送，先在本地提交"}
	// The coordinator hears it can say no, without the setting to say yes.
	r.term.set(sid, "waiting")
	r.step()
	r.later(workerSettles + time.Second)
	if got, _ := r.ok(lead, "orchestration check")["text"].(string); !strings.Contains(got, "worker-deny --dispatch "+id+" --request ask-1") || strings.Contains(got, "worker-approve") {
		t.Fatal(got)
	}
	r.refused("not_coordinator", sid, "orchestration worker-deny", flags...)
	r.refused("invalid_argument", sid, "orchestration worker-deny", append(flags, "from", "session:"+lead)...)
	r.refused("approval_not_found", lead, "orchestration worker-deny", "dispatch", id, "request", "ask-2", "reason", "x")
	r.refused("invalid_argument", lead, "orchestration worker-deny", "dispatch", id, "request", "ask-1", "reason", " ")
	select {
	case got := <-ch:
		t.Fatal("answered by a refused call:", got)
	default:
	}
	if got := r.ok(lead, "orchestration worker-deny", flags...); got["outcome"] != "denied" {
		t.Fatal(got)
	}
	if got := <-ch; got.Outcome != alrt.Rejected || got.DeviceName != "主控" {
		t.Fatal(got)
	}
	// The worker is told why.
	if got, _ := r.ok(sid, "orchestration check")["text"].(string); !strings.Contains(got, "不要推送，先在本地提交") {
		t.Fatal("the worker is not told why:", got)
	}
	if got := r.a.RecentAlerts(); len(got) == 0 || !strings.Contains(got[0].Message, "不要推送") {
		t.Fatal("the user is not told:", got)
	}
	r.refused("approval_not_found", lead, "orchestration worker-deny", flags...)
}

// A reason given with 拒绝 reaches the agent once it rests.
func TestTellAfterRefusal(t *testing.T) {
	r := newOrchRig(t)
	sid := r.coordinator()
	r.term.set(sid, "waiting")
	r.a.TellAfterRefusal(r.w.ID, sid, "我拒绝了刚才那一步，理由：别动生产库")
	time.Sleep(denySettles + 2*denyLooks)
	if got := r.term.get(sid).sent; len(got) != 0 {
		t.Fatal("typed in while it still asked:", got)
	}
	r.term.set(sid, "idle")
	r.eventually("the reason is sent", func() bool {
		sent := r.term.get(sid).sent
		return len(sent) == 1 && strings.Contains(sent[0], "别动生产库")
	})
}
