package shell

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func TestOrganizationServicesSettings(t *testing.T) {
	s, tt := newShell(t)
	tt.Frame()
	tt.Click("模型服务")
	s.mu.Lock()
	s.cloisterMember = cloisterMembership{Server: "https://example.org", State: "pending"}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("设备正在等待组织管理员批准，获批后会自动加载模型。") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	s.cloisterMember.State = "approved"
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "org", Owner: cloisterPluginName, Name: "测试项目"})
	s.orgModels = map[string]*orgCatalog{"org": {models: []string{"team/alpha", "team/beta"}}}
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("组织模型") || !tt.HasText("测试项目") || !tt.HasText("team/alpha") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("team/beta"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.saves.pending.Wait()
	st, err := s.App.Settings()
	if err != nil || st.OrganizationModel("org").Model != "team/beta" || st.DefaultCredential != "" {
		t.Fatalf("workspace choice %v, error %v", st.OrganizationModel("org"), err)
	}
}

func TestSettingsDiscoverCustomModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"data":[{"id":"listed-model"}]}`))
	}))
	defer srv.Close()
	s, tt := newShell(t)
	cr, err := s.App.Creds.AddCustom("自定义测试", srv.URL+"/v1", "openai-completions", "", "first-model")
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	tt.Frame()
	tt.Click("模型服务")
	tt.Frame()
	if err := tt.Click("管理模型"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { m := s.picks[cr.ID]; return m != nil && !m.fetching })
	if !tt.HasText("listed-model") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("listed-model"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.picks[cr.ID].filter = "manual-model"
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if err := tt.Click("添加模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { m := s.picks[cr.ID]; return m == nil || m.saveErr != "" })
	saved, err := s.App.Creds.Get(cr.ID)
	if err != nil || len(credentials.EnabledModels(saved)) != 3 || !tt.HasText("管理模型") {
		t.Fatal(err, tt.Texts())
	}
}
