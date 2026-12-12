package shell

import "strings"

// Resolve selections on the UI thread just before dispatch. Only send the
// public route name and settings, never the local credential or endpoint.
func (s *Shell) cloudSettings(plugin, id, action string, values map[string]any) {
	if plugin != cloisterPluginName || id != "cloister" || !strings.HasPrefix(action, "dispatch:") {
		return
	}
	kind := s.settings.RuntimeFor("")
	if v := s.views[strings.TrimPrefix(action, "dispatch:")]; v != nil {
		if task := v.tasks[v.current]; task != nil {
			kind = task.meta.RuntimeKind()
		} else if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
	}
	values["local_runtime"] = kind
	if cr := s.defaultCred(); cr != nil {
		m, _ := s.runModel(*cr)
		values["local_model"] = m.ID
		values["local_effort"] = s.runEffort(cr.ID, m)
	}
}
