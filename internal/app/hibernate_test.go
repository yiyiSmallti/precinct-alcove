package app

import "testing"

// Orchestration holds a worker until its dispatch settles, and the
// coordinator while its run has work left.
func TestOrchestratedSessions(t *testing.T) {
	r := newOrchRig(t)
	lead := r.coordinator()
	if held, ok := r.a.OrchestratedSessions(); !ok || len(held) != 0 {
		t.Fatalf("held before any run: %v %v", held, ok)
	}
	run := at(r.ok(lead, "orchestration run-create", "objective", "休眠"), "run", "id").(string)
	d := r.start(lead, "spec", "干活")
	sid := d["session"].(string)
	held, ok := r.a.OrchestratedSessions()
	if !ok || !held[sid] || !held[lead] {
		t.Fatalf("worker %s and coordinator %s not held: %v", sid, lead, held)
	}
	r.ok(sid, "orchestration send", "type", "worker_done", "outcome", "succeeded", "subject", "好了")
	r.step()
	r.eventually("the dispatch settles", func() bool { held, _ := r.a.OrchestratedSessions(); return !held[sid] })
	r.ok(lead, "orchestration run-close", "run", run, "yes", "true")
	r.eventually("the run closes", func() bool { held, _ := r.a.OrchestratedSessions(); return !held[lead] })

	// A task handed to another device is held too.
	r.a.setDispatched("handed", dispatched{device: "d"})
	if held, _ := r.a.OrchestratedSessions(); !held["handed"] {
		t.Fatalf("handed task not held: %v", held)
	}
}
