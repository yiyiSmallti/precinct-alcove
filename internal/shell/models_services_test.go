package shell

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// servicesPage is the 模型服务 page with n services of two models each, 服务 1
// connected first; service i has the models own-i-a and own-i-b.
func servicesPage(t *testing.T, n int) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1100, 1400)
	providers := []string{"openrouter", "deepseek-official", "openai", "anthropic", "google", "xai", "mistral"}
	for i := 1; i <= n; i++ {
		a, b := fmt.Sprintf("own-%d-a", i), fmt.Sprintf("own-%d-b", i)
		cr, err := s.App.Creds.Add(fmt.Sprintf("服务 %d", i), providers[(i-1)%len(providers)], "", "sk-x", a)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.App.Creds.SetModels(cr.ID, []string{a, b}); err != nil {
			t.Fatal(err)
		}
	}
	s.reload()
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabModel
	s.mu.Unlock()
	tt.Frame()
	return s, tt
}

func clickService(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame() // a menu's items are placed a frame after it opens
}

// A service is a line that says how many models it has and how many are
// picked; the models are in 管理模型's dialog, and 取消 keeps none of what
// was done there.
func TestServicesManageModels(t *testing.T) {
	s, tt := servicesPage(t, 1)
	if tt.HasText("own-1-b") || !tt.HasText("已选 2 个") || tt.HasText("共 ") {
		t.Fatalf("the line of a service with no list: %v", tt.Texts())
	}
	s.mu.Lock()
	s.creds[0].ReportedTotal = 40
	cr := s.creds[0]
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("共 40 个模型 · 已选 2 个") {
		t.Fatalf("the line does not count: %v", tt.Texts())
	}
	// open shows the dialog without asking the service over the network.
	open := func() {
		s.mu.Lock()
		s.modelLists = map[string]bool{cr.ID: true}
		s.openPick(s.creds[0])
		s.picks[cr.ID].fetching = false
		s.picks[cr.ID].remote = []string{"own-1-a", "own-1-c"}
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
	}
	tune := func() {
		s.mu.Lock()
		s.picks[cr.ID].context = map[string]int{"own-1-a": 64000}
		s.picks[cr.ID].efforts = map[string][]string{"own-1-a": {"low", "high"}}
		s.mu.Unlock()
		tt.Frame()
	}
	open()
	before, _ := tt.Find("own-1-c")
	clickService(t, tt, "own-1-c")
	clickService(t, tt, "own-1-b")
	if after, ok := tt.Find("own-1-c"); !ok || after.Y != before.Y {
		t.Errorf("a tick moved its row from %v to %v", before, after)
	}
	tune()
	if !tt.HasText("上下文 64K") {
		t.Errorf("the row does not say its new cap: %v", tt.Texts())
	}
	clickService(t, tt, "取消")
	got, err := s.App.Creds.Get(cr.ID)
	if err != nil || len(s.picks) != 0 || !slices.Equal(got.Models, []string{"own-1-a", "own-1-b"}) || len(got.Context)+len(got.Efforts) != 0 {
		t.Fatalf("取消 stored something: %+v %v", got, err)
	}
	open()
	clickService(t, tt, "own-1-c")
	clickService(t, tt, "own-1-b")
	tune()
	clickService(t, tt, "保存")
	until(t, tt, s, func() bool { return len(s.picks) == 0 })
	got, err = s.App.Creds.Get(cr.ID)
	if err != nil || !slices.Equal(got.Models, []string{"own-1-a", "own-1-c"}) || got.Context["own-1-a"] != 64000 || !slices.Equal(got.Efforts["own-1-a"], []string{"low", "high"}) {
		t.Fatalf("保存 stored %+v %v", got, err)
	}
	// Back to automatic clears both.
	open()
	s.mu.Lock()
	s.picks[cr.ID].context, s.picks[cr.ID].efforts = map[string]int{"own-1-a": 0}, nil
	s.mu.Unlock()
	tt.Frame()
	clickService(t, tt, "保存")
	until(t, tt, s, func() bool { return len(s.picks) == 0 })
	if got, err = s.App.Creds.Get(cr.ID); err != nil || len(got.Context)+len(got.Efforts) != 0 {
		t.Fatalf("automatic left %+v %v", got, err)
	}
}

// Many services get a search, by service or by model; a model's name leaves
// its service, with that model named on its line.
func TestServicesSearch(t *testing.T) {
	_, tt := servicesPage(t, servicesSearchable)
	if err := tt.Click("搜索服务或模型"); err == nil {
		t.Fatal("a short list has a search")
	}
	s, tt := servicesPage(t, servicesSearchable+1)
	clickService(t, tt, "搜索服务或模型")
	tt.Type("OWN-3-b")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("own-3-b") || tt.HasText("own-3-a") || tt.HasText("服务 2") {
		t.Fatalf("search by model: %v", tt.Texts())
	}
	for q, want := range map[string]string{"服务 4": "服务 4", "没有这个": "没有找到「没有这个」"} {
		s.mu.Lock()
		s.prefs.serviceQuery = q
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		if !tt.HasText(want) || tt.HasText("服务 2") {
			t.Fatalf("search %q: %v", q, tt.Texts())
		}
	}
}

// The default model and the background one are picked at the top, without
// opening a service.
func TestServicesDefaultModels(t *testing.T) {
	s, tt := servicesPage(t, servicesSearchable+1)
	// With the list searched empty, a service's name is the menu's alone.
	s.mu.Lock()
	s.prefs.serviceQuery = "没有这个"
	s.mu.Unlock()
	tt.Frame()
	var id string
	for _, cr := range s.creds {
		if cr.Label == "服务 2" {
			id = cr.ID
		}
	}
	clickService(t, tt, "服务 1 · own-1-a")
	clickService(t, tt, "服务 2")
	clickService(t, tt, "own-2-b")
	until(t, tt, s, func() bool {
		def := s.defaultCred()
		return def.ID == id && credentials.ModelOf(*def) == "own-2-b"
	})
	tt.Frame()
	if !tt.HasText("服务 2 · own-2-b") {
		t.Fatalf("the new default is not shown: %v", tt.Texts())
	}
	// Background work: another service's model, then the chat's again.
	same := "和对话相同（默认）"
	clickService(t, tt, same)
	clickService(t, tt, "服务 2")
	clickService(t, tt, "own-2-a")
	until(t, tt, s, func() bool { return s.settings.ToolModel == app.ToolModel{Credential: id, Model: "own-2-a"} })
	tt.Frame()
	clickService(t, tt, "服务 2 · own-2-a")
	clickService(t, tt, same)
	until(t, tt, s, func() bool { return s.settings.ToolModel == app.ToolModel{} })
}

// 添加服务 is at the list's name, and takes itself away again.
func TestServicesAddAtTop(t *testing.T) {
	_, tt := servicesPage(t, 3)
	if tt.HasText("自定义（兼容接口）") {
		t.Fatal("the services to add start open")
	}
	clickService(t, tt, "添加服务")
	add, ok := tt.Find("自定义（兼容接口）")
	first, ok2 := tt.Find("服务 3")
	if !ok || !ok2 || add.Y >= first.Y {
		t.Fatalf("the services to add are not over the list: %v %v", add, first)
	}
	clickService(t, tt, "DeepSeek")
	clickService(t, tt, "收起")
	if tt.HasText("自定义（兼容接口）") || tt.HasText("连接 DeepSeek") {
		t.Fatalf("收起 leaves the form: %v", tt.Texts())
	}
}
