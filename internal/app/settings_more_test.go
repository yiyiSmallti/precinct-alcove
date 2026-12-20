package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestMoreOptionsPersist(t *testing.T) {
	root := t.TempDir()
	open := func() *App {
		a, err := New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := open()
	st, _ := a.Settings()
	if !reflect.DeepEqual(st.More, MoreOptions{}) || netproxy.HTTP1() {
		t.Fatal("not the defaults:", st.More)
	}
	want := MoreOptions{Emulator: EmulatorOptions{Platform: "Android", Device: "avd:p", Name: "p"}, ComputerOff: true, HistorySkip: []string{"claude"}, HistoryDays: 7,
		PublishOff: true, ArchiveOff: true, AutoResults: "notify", AutoGrace: 60, AgentSurface: "terminal", AgentAutoUpdate: true, CacheTimer: 5, HTTP1: true,
		PairInterface: "en9", PairAddress: "home.example.com"}
	st.More = want
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if netproxy.HTTP1() {
		t.Fatal("changed under open connections")
	}
	a.Close()
	a = open()
	t.Cleanup(func() { a.Close(); netproxy.UseHTTP1(false) })
	if st, _ = a.Settings(); !reflect.DeepEqual(st.More, want) {
		t.Fatal(st.More)
	}
	if !netproxy.HTTP1() {
		t.Fatal("HTTP/1.1 is not on after a restart")
	}
	if _, err := a.PublishArtifactTo(t.Context(), "x", 1, ""); err == nil || !strings.Contains(err.Error(), "设置里关闭") {
		t.Fatal("published all the same:", err)
	}
	st.More.PublishOff = false
	a.SaveSettings(st)
	if _, err := a.PublishArtifactTo(t.Context(), "x", 1, ""); err == nil || strings.Contains(err.Error(), "设置里关闭") {
		t.Fatal(err)
	}
}

func TestDeviceRoom(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	if free, total := a.DiskSpace(); free == 0 || total < free {
		t.Fatal(free, total)
	}
	before := a.ChatHistoryBytes()
	dir := filepath.Join(a.Layout.Transcripts(), "w")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "t.json"), make([]byte, 1000), 0o600)
	if got := a.ChatHistoryBytes() - before; got != 1000 {
		t.Fatal(got)
	}
}

// Workers kept open by the setting stay, others close by themselves.
func TestOrchestrationKeepWorkers(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	done := func() (id, sid string) {
		d := r.start(lead, "spec", "小活")
		id, sid = d["id"].(string), d["session"].(string)
		r.ok("", "orchestration send", "from", "dispatch:"+id, "type", "worker_done", "outcome", "succeeded", "subject", "好了")
		r.term.set(sid, "idle")
		r.step()
		return
	}
	terminal := func(id string) any {
		return at(r.ok(lead, "orchestration worker-show", "dispatch", id), "dispatch", "terminal")
	}
	if err := r.a.SetOrchestration(Orchestration{KeepWorkers: true}); err != nil {
		t.Fatal(err)
	}
	id, sid := done()
	if got := terminal(id); got != "retained" {
		t.Fatal(got)
	}
	r.later(workerGrace * 3)
	r.quiet()
	if got := r.term.get(sid).status; got != "idle" {
		t.Fatal("closed:", got)
	}
	r.a.SetOrchestration(Orchestration{})
	if got := terminal(id); got != "reclaimable" {
		t.Fatal(got)
	}
}

func TestOrchestrationCoordinatorApproves(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	d := r.start(lead, "spec", "要权限的活", "keep-open", "true")
	id, sid := d["id"].(string), d["session"].(string)
	ch, done := r.a.TrackExternalApproval(r.w.ID, "terminal:"+sid, alrt.ApprovalRequest{RequestID: "ask-1", SessionID: sid, ToolName: "Bash", Reason: "git push"})
	defer done()
	flags := []string{"dispatch", id, "request", "ask-1", "reason", "在任务范围内"}
	r.refused("approval_off", lead, "orchestration worker-approve", flags...)
	if err := r.a.SetOrchestration(Orchestration{Approve: true}); err != nil {
		t.Fatal(err)
	}
	r.refused("not_coordinator", sid, "orchestration worker-approve", flags...)
	r.refused("not_coordinator", r.coordinator(), "orchestration worker-approve", flags...)
	r.refused("invalid_argument", sid, "orchestration worker-approve", append(flags, "from", "session:"+lead)...)
	r.refused("approval_not_found", lead, "orchestration worker-approve", "dispatch", id, "request", "ask-2", "reason", "x")
	select {
	case got := <-ch:
		t.Fatal("answered by a refused call:", got)
	default:
	}
	// The coordinator hears how once the worker has waited for a moment.
	r.term.set(sid, "waiting")
	r.step()
	r.later(workerSettles + time.Second)
	if got, _ := r.ok(lead, "orchestration check")["text"].(string); !strings.Contains(got, "git push") || !strings.Contains(got, "--request ask-1") {
		t.Fatal(got)
	}
	r.ok(lead, "orchestration worker-approve", flags...)
	if got := <-ch; got.Outcome != alrt.AllowedOnce || got.DeviceName != "主控" {
		t.Fatal(got)
	}
	if got := r.a.RecentAlerts(); len(got) == 0 || !strings.Contains(got[0].Message, "在任务范围内") {
		t.Fatal("the user is not told:", got)
	}
	r.refused("approval_not_found", lead, "orchestration worker-approve", flags...)
}
