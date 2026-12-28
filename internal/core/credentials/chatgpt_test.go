package credentials

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatGPTSecretLifecycle(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "credentials.json"), Secrets: &MemorySecrets{}}
	if _, err := s.Add("bad", ChatGPT, "", "not-an-api-key", ""); err == nil {
		t.Fatal("accepted manual key")
	}
	auth := ChatGPTAuth{"access-test", "refresh-test", time.Now().Add(time.Hour).UnixMilli()}
	c, err := s.AddChatGPT("personal", auth)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil || bytes.Contains(b, []byte(auth.Access)) || bytes.Contains(b, []byte(auth.Refresh)) {
		t.Fatal("secret in metadata or missing metadata")
	}
	p, m, env, err := s.LaunchEnv(c.ID)
	if err != nil || p != ChatGPT || m == "" || len(env) != 0 {
		t.Fatal("invalid runtime environment")
	}
	var calls atomic.Int32
	renew := func(old string) (ChatGPTAuth, error) {
		calls.Add(1)
		if old != auth.Refresh {
			t.Error("wrong refresh token")
		}
		return ChatGPTAuth{"access-next", "refresh-next", time.Now().Add(time.Hour).UnixMilli()}, nil
	}
	if access, err := s.ChatGPTAccess(c.ID, renew); err != nil || access != auth.Access || calls.Load() != 0 {
		t.Fatal("token cache miss")
	}
	// Restart: only the vault and metadata survive.
	s = &Store{Path: s.Path, Secrets: s.Secrets}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if access, err := s.ChatGPTAccess(c.ID, renew); err != nil || access != "access-next" {
				t.Error("rotation failed")
			}
		})
	}
	wg.Wait()
	if token, err := s.Key(c.ID); err != nil || token != "refresh-next" || calls.Load() != 1 {
		t.Fatal("rotation not serialized and persisted")
	}
	if err := s.Remove(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChatGPTAccess(c.ID, renew); err == nil {
		t.Fatal("removed account still usable")
	}
}

func TestChatGPTRemoveDuringRefresh(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "credentials.json"), Secrets: &MemorySecrets{}}
	c, err := s.AddChatGPT("personal", ChatGPTAuth{"a", "r", time.Now().Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ChatGPTAccess(c.ID, func(string) (ChatGPTAuth, error) {
		if err := s.Remove(c.ID); err != nil {
			t.Fatal(err)
		}
		return ChatGPTAuth{"new", "rotated", time.Now().Add(time.Hour).UnixMilli()}, nil
	})
	if err == nil {
		t.Fatal("deleted during refresh")
	}
	if _, err := s.Secrets.Get(secretKey(c.ID)); err != ErrNotFound {
		t.Fatal("secret resurrected")
	}
}

func TestChatGPTAccountModels(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "credentials.json"), Secrets: &MemorySecrets{}}
	add := func(label string) string {
		t.Helper()
		c, err := s.AddChatGPT(label, ChatGPTAuth{"access", "refresh", time.Now().Add(time.Hour).UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	id, other := add("A"), add("B")
	data := []byte(`[{"id":"new","context_window":272000,"max_context_window":872000,"supported_reasoning_levels":[{"effort":"high"}]}, {"id":"new"}, {"id":"  "}, {"id":"another"}]`)
	want := []string{"new", "another"}
	if got, err := s.SaveChatGPTModels(id, data); err != nil || !slices.Equal(got, want) {
		t.Fatalf("catalog: %v, %v", got, err)
	}
	for _, bad := range []string{"[]", "invalid", `[{"id":""}]`} {
		if _, err := s.SaveChatGPTModels(id, []byte(bad)); err == nil {
			t.Fatal("accepted unusable catalog")
		}
	}
	c, err := s.Get(id)
	if err != nil || ModelOf(c) != "new" || !slices.Equal(EnabledModels(c), want) || c.ReportedContext["new"] != 272000 || c.ReportedTotal != 2 || !slices.Equal(c.ReportedEfforts["new"], []string{"high"}) {
		t.Fatalf("lost cached model data: %+v, %v", c, err)
	}
	if c.ReportedMaxContext["new"] != 872000 {
		t.Fatalf("lost account maximum: %v", c.ReportedMaxContext)
	}
	if otherCred, err := s.Get(other); err != nil || len(otherCred.ReportedModels) != 0 || len(otherCred.ReportedMaxContext) != 0 {
		t.Fatal("catalog crossed account boundary")
	}
	if err := s.SetContext(id, "new", 500000); err != nil {
		t.Fatal(err)
	}
	// A refresh can change just the maximum. Invalid or missing limits
	// must not keep a stale maximum or overwrite the user's choice.
	for _, tc := range []struct {
		maximum string
		want    int
	}{
		{"750000", 750000}, {"null", 0}, {"250000", 0}, {"-1", 0}, {`"invalid"`, 0},
	} {
		data := []byte(`[{"id":"new","context_window":272000,"max_context_window":` + tc.maximum + `},{"id":"another"}]`)
		if _, err := s.SaveChatGPTModels(id, data); err != nil {
			t.Fatal(err)
		}
		c, err := s.Get(id)
		if err != nil || c.ReportedMaxContext["new"] != tc.want || c.ReportedContext["new"] != 272000 || c.Context["new"] != 500000 {
			t.Fatalf("maximum %s: %+v, %v", tc.maximum, c, err)
		}
	}
	if err := s.SetModels(id, []string{"manual"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModel(id, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveChatGPTModels(id, []byte(`[{"id":"next"}]`)); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(id)
	if err != nil || !slices.Equal(EnabledModels(c), []string{"manual"}) || !slices.Equal(c.ReportedModels, []string{"next"}) || c.ReportedTotal != 1 {
		t.Fatalf("explicit selection changed: %+v, %v", c, err)
	}
}
