package app

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// TestProp_RemoteCredentialRemoveLeavesNoDanglingRefs: over any sequence of
// credentials added, chosen as default or as the web-search model and
// removed by a remote controller, the settings never point at a credential
// that no longer exists.
//
// Covers a77aa00 (#73): "远程删除凭据清理默认/搜索引用".
func TestProp_RemoteCredentialRemoveLeavesNoDanglingRefs(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "app")
		if err != nil {
			t.Fatal(err)
		}
		a, err := New(Config{DataDir: dir, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		peer := mesh.TrustedPeer{DeviceID: "ctrl", Role: mesh.RoleFull}
		call := func(method string, params any) any {
			p, _ := json.Marshal(params)
			res, err := a.HandleRemoteRequest(context.Background(), peer, method, p)
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			return res
		}
		var ids []string
		ops := rapid.IntRange(1, 12).Draw(t, "ops")
		for i := 0; i < ops; i++ {
			op := rapid.SampledFrom([]string{"add", "default", "search", "remove"}).Draw(t, "op")
			if op != "add" && len(ids) == 0 {
				op = "add"
			}
			switch op {
			case "add":
				cr := call(mesh.MethodCredentialAdd, mesh.CredentialAddRequest{Provider: "openai", Label: "k", Key: "sk-test"}).(*credentials.Credential)
				ids = append(ids, cr.ID)
			case "default":
				call(mesh.MethodCredentialDefault, mesh.CredentialIDRequest{ID: rapid.SampledFrom(ids).Draw(t, "id")})
			case "search":
				st, _ := a.Settings()
				st.WebSearch = WebSearch{Kind: SearchModel, Credential: rapid.SampledFrom(ids).Draw(t, "id")}
				if err := a.SaveSettings(st); err != nil {
					t.Fatal(err)
				}
			case "remove":
				k := rapid.IntRange(0, len(ids)-1).Draw(t, "which")
				call(mesh.MethodCredentialRemove, mesh.CredentialIDRequest{ID: ids[k]})
				ids = append(ids[:k], ids[k+1:]...)
			}
			st, _ := a.Settings()
			for what, ref := range map[string]string{"default credential": st.DefaultCredential, "web search credential": st.WebSearch.Credential} {
				if ref != "" && !slices.Contains(ids, ref) {
					t.Fatalf("%s %q points at a removed credential (live %v)", what, ref, ids)
				}
			}
		}
	})
}
