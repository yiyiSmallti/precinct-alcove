//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestBotDiscussionIndex(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.Node == "" || cfg.IndexBin == "" {
		t.Skip("Index runtime not staged")
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		var request struct{ Tools []json.RawMessage }
		if json.Unmarshal(body, &request) != nil || len(request.Tools) != 0 {
			t.Error("discussion offered tools")
		}
		if strings.Contains(string(body), "只读巡视") {
			return nil, `{"suggestions":[{"title":"检查任务清单","why":"有未完成的事","ask":"请检查任务清单"}]}`
		}
		if strings.Contains(string(body), "你是群聊成员 写手") {
			return nil, "@审阅 请检查"
		}
		return nil, "已检查"
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("fake", "deepseek-official", model.URL, "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	b, err := a.NewContact(bots.DirectoryBot{Name: "写手", Soul: "写文档"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.NewContact(bots.DirectoryBot{Name: "审阅", Soul: "审文档"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.CreateRoom("文档", []string{b.ID, c.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	// 写手 names 审阅 in its reply: members do not bring in each other.
	if err = a.SendRoom(ctx, r.ID, "@写手 写一份提纲"); err != nil {
		t.Fatal(err)
	}
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) != 1 || len(rooms[0].Posts) != 2 {
		t.Fatal(err, rooms)
	}
	if err = a.SavePatrol(b.ID, Patrol{On: true}); err != nil {
		t.Fatal(err)
	}
	p, err := a.PatrolNow(ctx, b.ID)
	if err != nil || len(p.Items) != 1 || p.Items[0].Title != "检查任务清单" {
		t.Fatal(err, p)
	}
}
