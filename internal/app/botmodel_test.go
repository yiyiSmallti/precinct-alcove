package app

import (
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestIndexInboxModelScope(t *testing.T) {
	a := chatApp(t)
	cr, err := a.Creds.Add("OpenAI", "openai", "", "sk-test", "gpt-6.1")
	if err != nil {
		t.Fatal(err)
	}
	pick := BotModel{Credential: cr.ID, Model: "gpt-6.1"}
	if err := a.SetBotModel(bots.IndexID, &pick); err != nil {
		t.Fatal(err)
	}
	if err := a.SetBotModel(bots.IndexID, &BotModel{Credential: cr.ID, Model: "disabled"}); err == nil {
		t.Fatal("accepted disabled model")
	}
	if err := a.SetBotModel("missing", &pick); err == nil {
		t.Fatal("accepted unknown bot")
	}
	dir := filepath.Join(a.Layout.Root, "bot")
	if m := a.pluginBotModel(dailyBrain, "daily", dir); m == nil || *m != pick {
		t.Fatalf("personal Index pick: %+v", m)
	}
	if a.pluginBotModel("other", "daily", dir) != nil || a.pluginBotModel(dailyBrain, connectorProfile, dir) != nil || a.pluginBotModel(dailyBrain, "daily", filepath.Join(dir, "other")) != nil {
		t.Fatal("Index model escaped its inbox")
	}
	if err := a.SetBotModel(bots.IndexID, nil); err != nil {
		t.Fatal(err)
	}
	if m := a.pluginBotModel(dailyBrain, "daily", dir); m != nil {
		t.Fatalf("persisted after switching back to default: %+v", m)
	}
}
