package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// flakySecrets is an in-memory SecretStore whose Set and Delete fail when
// the test says so (a locked keychain, a refused prompt).
type flakySecrets struct {
	mu         sync.Mutex
	m          map[string][]byte
	failSet    bool
	failDelete bool
}

func (s *flakySecrets) Set(k string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failSet {
		return errors.New("keychain refused")
	}
	s.m[k] = append([]byte(nil), v...)
	return nil
}

func (s *flakySecrets) Get(k string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[k]
	if !ok {
		return nil, ErrNotFound
	}
	return v, nil
}

func (s *flakySecrets) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failDelete {
		return errors.New("keychain refused")
	}
	if _, ok := s.m[k]; !ok {
		return ErrNotFound
	}
	delete(s.m, k)
	return nil
}

func (s *flakySecrets) credentialIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for k := range s.m {
		if id, ok := strings.CutPrefix(k, "credential/"); ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// TestProp_RemoveNeverOrphansKey: over any sequence of adds and removes,
// with the system credential store refusing writes or deletes at random,
// the keys in the store and the records on disk name the same credentials:
// a key is never left behind without a record (so it can still be removed),
// and a record never points at a missing key. Covers 9ce66dd (Remove wrote
// the records first, then a refused key delete left an orphaned key).
func TestProp_RemoveNeverOrphansKey(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(root, "c")
		if err != nil {
			t.Fatal(err)
		}
		sec := &flakySecrets{m: map[string][]byte{}}
		s := &Store{Path: filepath.Join(dir, "credentials.json"), Secrets: sec}
		var known []string
		steps := rapid.IntRange(1, 12).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			sec.failSet = rapid.IntRange(0, 3).Draw(t, "failSet") == 0
			sec.failDelete = rapid.IntRange(0, 2).Draw(t, "failDelete") == 0
			if len(known) == 0 || rapid.Bool().Draw(t, "add") {
				c, err := s.Add("k", "deepseek-official", "", "sk-secret", "")
				if err == nil {
					known = append(known, c.ID)
				}
			} else {
				j := rapid.IntRange(0, len(known)-1).Draw(t, "which")
				if err := s.Remove(known[j]); err == nil {
					known = append(known[:j], known[j+1:]...)
				}
			}
			recs, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, c := range recs {
				ids = append(ids, c.ID)
			}
			sort.Strings(ids)
			if keys := sec.credentialIDs(); strings.Join(keys, ",") != strings.Join(ids, ",") {
				t.Fatalf("step %d: keys %v, records %v", i, keys, ids)
			}
		}
	})
}

// TestProp_SearchEndpointDeepSeek: a DeepSeek credential's search endpoint is
// its Anthropic Messages API, /anthropic/v1 under the chat address, whether the
// address is left empty or written with or without /v1, trailing slashes or
// /anthropic. Covers c405913 (a written address gave the chat API's /v1).
func TestProp_SearchEndpointDeepSeek(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		host := rapid.SampledFrom([]string{"", "https://api.deepseek.com", "http://127.0.0.1:8787", "https://gw.example/deepseek"}).Draw(t, "host")
		base := host
		if host != "" {
			base += rapid.SampledFrom([]string{"", "/anthropic"}).Draw(t, "anthropic")
			base += rapid.SampledFrom([]string{"", "/v1"}).Draw(t, "v1")
			base += strings.Repeat("/", rapid.IntRange(0, 2).Draw(t, "slashes"))
		}
		got, ok := SearchEndpoint(Credential{Provider: "deepseek-official", BaseURL: base})
		want := host
		if want == "" {
			want = "https://api.deepseek.com"
		}
		want += "/anthropic/v1"
		if !ok || got != want {
			t.Fatalf("SearchEndpoint(%q) = %q, %v; want %q", base, got, ok, want)
		}
	})
}
