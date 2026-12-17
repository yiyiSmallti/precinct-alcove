package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/vault"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
)

func TestVaultHostScope(t *testing.T) {
	var shown []vault.Review
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Node: "node", ConfirmVault: func(_ context.Context, r vault.Review) bool { shown = append(shown, r); return false }})
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Create("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.pluginChan.start(t.Context(), "vault-"+a.Identity.ID[:8]); err != nil {
		t.Fatal(err)
	}
	defer a.pluginChan.close()
	for _, tc := range []struct{ index, read, want bool }{{false, false, false}, {true, true, false}, {true, false, true}} {
		path, err := a.runtimeMCPConfig(w.Profile, w.Dir, tc.read, tc.index)
		if err != nil {
			t.Fatal(err)
		}
		var data []byte
		if path != "" {
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(string(data), "alcove_vault_request") != tc.want {
			t.Fatalf("wrong tool scope: %+v", tc)
		}
	}
	ask := func(target, method, params string) error {
		_, err := a.pluginChan.Request(t.Context(), &hostipc.Attachment{Target: target}, method, json.RawMessage(params))
		return err
	}
	const good = `{"name":"orders","auth":"Basic","session":"chat-1"}`
	if ask(mcpOwner("plugin", w.ID), "vault.request", good) == nil || ask(vaultOwner+"missing", "vault.request", good) == nil || ask(vaultOwner+w.ID, "file.open", good) == nil {
		t.Fatal("unauthorized operation")
	}
	for _, params := range []string{`{"name":"orders","auth":"Basic"}`, `{"name":"orders","auth":"Custom","session":"chat-1"}`, `{"name":"orders","auth":"Basic","session":"chat-1","url":"http://example.com"}`} {
		_ = ask(vaultOwner+w.ID, "vault.request", params)
	}
	if len(shown) != 0 {
		t.Fatal("invalid request reached user")
	}
	if err := ask(vaultOwner+w.ID, "vault.request", good); err != nil {
		t.Fatal(err)
	}
	if len(shown) != 1 || shown[0].Workspace != w.ID || shown[0].Session != "chat-1" || !shown[0].Collect {
		t.Fatal("wrong input prompt")
	}
}
