package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"testing"
)

func TestCloudSelection(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creds = []credentials.Credential{{ID: "c1", Provider: "deepseek-official", Model: "deepseek-v4-flash", Efforts: map[string][]string{"deepseek-v4-flash": {"low", "high"}}}}
	s.settings.SetEffortFor("c1", "deepseek-v4-flash", "high")
	fields := map[string]any{}
	s.cloudSettings("other", "cloister", "dispatch:w1", fields)
	s.cloudSettings(cloisterPluginName, "cloister", "submit", fields)
	if len(fields) != 0 {
		t.Fatal(fields)
	}
	s.settings.DefaultRuntime = "index"
	s.cloudSettings(cloisterPluginName, "cloister", "dispatch:other", fields)
	if len(fields) != 3 || fields["local_runtime"] != "index" || fields["local_model"] != "deepseek-v4-flash" || fields["local_effort"] != "high" {
		t.Fatal(fields)
	}
	v.draftRuntime = "dsh"
	s.settings.SetEffortFor("c1", "deepseek-v4-flash", "low")
	s.cloudSettings(cloisterPluginName, "cloister", "dispatch:w1", fields)
	if fields["local_runtime"] != "dsh" || fields["local_effort"] != "low" {
		t.Fatal(fields)
	}
}
