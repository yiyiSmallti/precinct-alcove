package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestRemoveBotReimport(t *testing.T) {
	for _, mode := range []string{"archive", "wipe"} {
		t.Run(mode, func(t *testing.T) {
			a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			const id = "helper"
			old, err := a.PutBot(bots.Def{ID: id, Name: "原助手", Source: bots.SourceSelf}, "原助手")
			if err != nil {
				t.Fatal(err)
			}
			def, err := a.Creds.Add("默认服务", "deepseek-official", "", "test-default", "deepseek-v4-pro")
			if err != nil {
				t.Fatal(err)
			}
			other, err := a.Creds.Add("原服务", "openai", "", "test-other", "gpt-6.1")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.SaveSettings(Settings{DefaultCredential: def.ID}); err != nil {
				t.Fatal(err)
			}
			if err := a.SetBotModel(id, &BotModel{Credential: other.ID}); err != nil {
				t.Fatal(err)
			}
			if m := a.botModelForDir(old.Dir); m == nil || m.Credential != other.ID {
				t.Fatalf("initial model %+v", m)
			}
			if _, err := a.SendToBot(t.Context(), old.Home, id, "不要交给新助手"); err != nil {
				t.Fatal(err)
			}
			if conv, err := a.BotConversation("", id); err != nil || len(conv.Messages) != 1 || conv.Messages[0].Status != "queued" {
				t.Fatalf("not queued: %+v %v", conv, err)
			}
			if _, err := a.Chats.Upsert("elsewhere", id, bots.Message{ID: "remote", Text: "remote history"}); err != nil {
				t.Fatal(err)
			}
			if err := a.RemoveBot(id, mode == "wipe"); err != nil {
				t.Fatal(err)
			}
			archives, err := filepath.Glob(filepath.Join(a.Chats.Dir, old.Home, ".removed-"+id+"-*.json"))
			if err != nil || mode == "archive" && len(archives) != 1 || mode == "wipe" && len(archives) != 0 {
				t.Fatalf("archives %v: %v", archives, err)
			}
			if mode == "archive" {
				if data, err := os.ReadFile(archives[0]); err != nil || !bytes.Contains(data, []byte("不要交给新助手")) {
					t.Fatalf("missing archived message: %v", err)
				}
			}
			origin := bots.Store{Dir: t.TempDir(), Device: "another"}
			if _, err := origin.Put(bots.Def{ID: id, Name: "新助手", Source: bots.SourceSelf}, "新助手"); err != nil {
				t.Fatal(err)
			}
			examples := filepath.Join(origin.Dir, id, "examples")
			if err := os.Mkdir(examples, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(examples, "hello.md"), []byte("---\ninput: 你好\nexpect: 你好\n---\n"), 0600); err != nil {
				t.Fatal(err)
			}
			data, file, err := origin.Export(id)
			if err != nil {
				t.Fatal(err)
			}
			page, err := a.ImportBot(t.Context(), data, file)
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := a.ConfirmBotImport(t.Context(), page.Draft, page.Stamp, nil)
			if err != nil {
				t.Fatal(err)
			}
			if fresh.ID != old.ID || fresh.Name == old.Name {
				t.Fatalf("unexpected replacement: %+v", fresh)
			}
			if conv, err := a.BotConversation("", id); err != nil || len(conv.Messages) != 0 {
				t.Fatalf("inherited queue: %+v %v", conv, err)
			}
			a.forQueuedMessages(id, func(m bots.Message) {
				t.Errorf("old message delivered to replacement: %s", m.ID)
			})
			if conv, err := a.BotConversation("elsewhere", id); err != nil || len(conv.Messages) != 1 {
				t.Fatalf("other home: %+v %v", conv, err)
			}
			if pick, ok := a.BotModelOf(id); ok || a.botModelForDir(fresh.Dir) != nil {
				t.Fatalf("inherited pick: %+v", pick)
			}
			if route, _, err := a.BotRoute(id); err != nil || route.ID != def.ID {
				t.Fatalf("wrong route %s: %v", route.ID, err)
			}
			if _, err := a.Creds.Get(other.ID); err != nil {
				t.Fatalf("shared credential removed: %v", err)
			}
		})
	}
}

func TestRemoveBotSettingsAndRollback(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := a.PutBot(bots.Def{ID: "helper", Name: "助手", Source: bots.SourceSelf}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendToBot(t.Context(), "", b.ID, "queued"); err != nil {
		t.Fatal(err)
	}
	delivered := false
	a.forQueuedMessages(b.ID, func(m bots.Message) {
		delivered = true
		if err := a.RemoveBot(b.ID, true); err == nil {
			t.Fatal("deleted during delivery")
		}
	})
	if !delivered {
		t.Fatal("message was not queued")
	}
	path := a.Layout.Settings()
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveBot(b.ID, true); err == nil {
		t.Fatal("deleted with unreadable configuration")
	}
	if conv, err := a.BotConversation("", b.ID); err != nil || len(conv.Messages) != 1 {
		t.Fatalf("chat not restored: %v %v", conv, err)
	}
	raw := []byte(`{"future":123,"bots":{"new":42,"models":{"helper":{"credential":"old"},"maker":{"credential":"keep","other":99}}}}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveBot(b.ID, true); err != nil {
		t.Fatal(err)
	}
	if backup, err := os.ReadFile(path + ".before-bot-removal.bak"); err != nil || !bytes.Equal(raw, backup) {
		t.Fatalf("wrong backup %q: %v", backup, err)
	}
	var got struct {
		Future int
		Bots   struct {
			New    int
			Models map[string]struct {
				Credential string
				Other      int
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &got) != nil || got.Future != 123 || got.Bots.New != 42 || len(got.Bots.Models) != 1 || got.Bots.Models["maker"].Credential != "keep" || got.Bots.Models["maker"].Other != 99 {
		t.Fatalf("settings %q: %v", data, err)
	}
}
