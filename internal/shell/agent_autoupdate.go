package shell

import (
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const (
	// autoUpdateEvery is how often an app left open looks for new versions
	// of the agents the user lets it update.
	autoUpdateEvery = time.Hour
	// autoUpdateRetry is how long a version that did not go in waits for
	// its next try.
	autoUpdateRetry = 24 * time.Hour
)

// autoTry is the last automatic update of an agent: to which version, and
// when.
type autoTry struct {
	version string
	at      time.Time
}

// due reports whether an update to version may be tried at now: a version
// that was tried and did not go in must not be tried on every look.
func (t autoTry) due(version string, now time.Time) bool {
	return t.version != version || now.Sub(t.at) >= autoUpdateRetry
}

// autoUpdateAgent updates the first agent that has a new version and is not
// in use, through the page's serialized package operations: the look after
// it takes the next one.
func (s *Shell) autoUpdateAgent() {
	st := &s.agents
	if s.quitting.Load() || s.isRemote() || st.report == nil {
		return
	}
	s.armAutoUpdate()
	for _, op := range st.ops {
		if op.running {
			return
		}
	}
	now := time.Now()
	for _, a := range s.agentReport(st.report).Agents {
		if !canAutoUpdate(a) || !st.autoTried[a.ID].due(a.Latest, now) || s.agentInUse(a.ID) {
			continue
		}
		if st.autoTried == nil {
			st.autoTried = map[string]autoTry{}
		}
		st.autoTried[a.ID] = autoTry{a.Latest, now}
		s.agentOp(a, "更新", a.InstallCommand())
		return
	}
}

// armAutoUpdate has the next look come by itself while an agent may update
// by itself.
func (s *Shell) armAutoUpdate() {
	st := &s.agents
	if st.autoTimer || !wantsAutoUpdate(s.agentReport(st.report)) {
		return
	}
	st.autoTimer = true
	time.AfterFunc(autoUpdateEvery, func() { s.post(s.autoUpdateTick) })
}

func (s *Shell) autoUpdateTick() {
	s.agents.autoTimer = false
	if s.quitting.Load() {
		return
	}
	s.armAutoUpdate() // now: the look may never answer
	if s.agents.autoTimer && !s.isRemote() {
		s.detectAgents()
	}
}

func wantsAutoUpdate(r *agents.Report) bool {
	if r == nil {
		return false
	}
	for _, a := range r.Agents {
		if a.Pref.AutoUpdate && !a.Pref.Disabled && a.Installed() {
			return true
		}
	}
	return false
}

// agentInUse reports whether the agent's command runs for Alcove now, in a
// session of its own or as a runtime: its files must not change under it.
func (s *Shell) agentInUse(id string) bool {
	for _, v := range s.views {
		for _, tk := range v.tasks {
			if tk.isTerminal() && tk.meta.Terminal.Program == id && tk.term != nil && (tk.term.alive() || tk.term.launching) {
				return true
			}
			if !tk.isTerminal() && tk.session.Running() && agentOfKind(tk.meta.RuntimeKind()) == id {
				return true
			}
		}
	}
	if s.App != nil {
		for _, r := range s.App.RunningRuntimes() {
			if agentOfKind(r.Kind) == id {
				return true
			}
		}
	}
	return false
}

// agentOfKind is the agent whose command a runtime kind runs. A managed
// runtime counts too: it may run the installed command.
func agentOfKind(kind string) string {
	base := strings.TrimSuffix(alrt.NormalizeKind(kind), "-native")
	if base == "claude-code" {
		return termsess.Claude
	}
	return base
}

func canAutoUpdate(a agents.Status) bool {
	return a.Pref.AutoUpdate && !a.Pref.Disabled && a.Pref.Path == "" && a.Managed && a.HasManager && a.Installed() && a.Outdated() && a.Supported() && a.Manager != agents.Script && a.InstallCommand() != a.VendorInstall()
}
