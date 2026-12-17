//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// A bot explicitly given Index must be able to send a card's brief through
// the built-in runtime, not just show the grant on its page.
func TestBotIndexExecutor(t *testing.T) {
	ctx := t.Context()
	model, err := fakeopenai.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	work := shortTemp(t)
	a := testApp(t, work, app.Config{MeshListenAddr: "-"})
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startFakeBrain(t, ctx, a, work)
	cred, err := a.Creds.AddCustom("本地测试", model.URL+"/v1", "openai-completions", "sk-e2e-test", "fake-custom")
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBotExecutors("code", []string{"index"}); err != nil {
		t.Fatal(err)
	}
	card, err := a.CreateCard(ctx, app.CardInput{Title: "检查项目", Assignee: "code", WorkspaceID: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, a, card.ID)
	if _, err := a.SandboxOpen(ctx, "code", card.ID, a.Identity.ID, "", app.HandNeeds{Executors: []string{"index"}}); err != nil {
		t.Fatal(err)
	}
	const brief = "bot-index-test-brief"
	res, err := a.CardTaskStart(ctx, "code", card.ID, app.CardTaskRequest{Executor: "index", Brief: brief})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if strings.Contains(strings.Join(model.Bodies(), ""), brief) {
			return
		}
	}
	t.Fatalf("session %s did not reach the model", res.SessionID)
}
