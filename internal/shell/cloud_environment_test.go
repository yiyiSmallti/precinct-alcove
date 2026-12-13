package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"testing"
)

func TestCloudSelection(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.OrganizationModels = map[string]app.OrganizationModel{"w1": {Credential: "private", Model: "custom-model", Effort: "low"}}
	fields := map[string]any{}
	s.cloudSettings("other", "cloister", "dispatch:w1", fields)
	s.cloudSettings(cloisterPluginName, "cloister", "submit", fields)
	if len(fields) != 0 {
		t.Fatal(fields)
	}
	s.settings.DefaultRuntime = "index"
	s.cloudSettings(cloisterPluginName, "cloister", "dispatch:other", fields)
	if len(fields) != 4 || fields["local_runtime"] != "index" || fields["selected_model"] != "auto" || fields["model_source"] != "organization" {
		t.Fatal(fields)
	}
	v.draftRuntime = "dsh"
	plan :=
		s.cloudSettings(cloisterPluginName, "cloister", "dispatch:w1", fields)
	if plan == nil || len(fields) != 4 || fields["model_source"] != "device" || fields["selected_model"] != "custom-model" || fields["local_runtime"] != "dsh" || fields["local_effort"] != "low" {
		t.Fatal(fields)
	}
}
