package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"strings"
)

type devicePlan struct {
	id     string
	choice app.OrganizationModel
	remote bool
}

// Resolve selections on the UI thread just before dispatch. Only send the
// public route name and settings, never the local credential or endpoint.
func (s *Shell) cloudSettings(plugin, id, action string, values map[string]any) *devicePlan {
	if plugin != cloisterPluginName || id != "cloister" || !strings.HasPrefix(action, "dispatch:") {
		return nil
	}
	ws := strings.TrimPrefix(action, "dispatch:")
	kind := s.settings.ProjectRuntime(ws)
	if v := s.views[strings.TrimPrefix(action, "dispatch:")]; v != nil {
		if task := v.tasks[v.current]; task != nil {
			kind = task.meta.RuntimeKind()
		} else if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
	}
	values["local_runtime"] = kind
	choice := s.settings.OrganizationModel(ws)
	values["selected_model"] = choice.Model
	values["model_source"] = choice.Source()
	values["local_effort"] = choice.Effort
	if choice.Credential != "" {
		return &devicePlan{ws, choice, s.isRemote()}
	}
	return nil
}
