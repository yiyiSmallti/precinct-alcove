package app

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// With the browser switched off for agents, none of them is given it, and
// another device cannot switch it back on.
func TestBrowserSettingsAgentOff(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Node: "node", Browser: testBrowserHost{}})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.pluginChan.start(t.Context(), "browser-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	defer a.pluginChan.close()
	offered := func() bool { _, ok := a.browserServer("w", "", ""); return ok }
	if !offered() {
		t.Fatal("not offered by default")
	}
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.SidebarGTD = !st.SidebarGTD
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveBrowserOptions(BrowserOptions{AgentOff: true, Home: "https://example.com"}); err != nil {
		t.Fatal(err)
	}
	if offered() {
		t.Fatal("still offered")
	}
	got, err := a.Settings()
	if err != nil || got.SidebarGTD != st.SidebarGTD || got.Browser.Home != "https://example.com" {
		t.Fatalf("%+v %v", got.Browser, err)
	}
	raw, _ := json.Marshal(st) // as another device last saw it
	if _, err := a.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{Role: mesh.RoleFull}, mesh.MethodSettingsSave, raw); err != nil {
		t.Fatal(err)
	}
	if offered() {
		t.Fatal("another device switched it on")
	}
}
