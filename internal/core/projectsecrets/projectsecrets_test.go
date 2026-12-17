package projectsecrets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestStoreVaultLifecycleAndNoPlaintextOnDisk(t *testing.T) {
	dir := t.TempDir()
	secrets := &credentials.MemorySecrets{}
	store := NewStore(dir, secrets)
	if store.Path != filepath.Join(dir, "project-secrets.json") {
		t.Fatalf("path = %q", store.Path)
	}
	if err := store.Save("ws1", Entry{Name: "api_token", Provider: ProviderVault, Required: true, Description: "first"}, "super-secret-value"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "super-secret-value") {
		t.Fatalf("secret value leaked into %s", store.Path)
	}
	got, ok, err := store.Get("ws1", "api_token")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.Name != "API_TOKEN" || !got.HasValue || got.Required != true || got.StageOf() != StageRuntime {
		t.Errorf("saved entry = %+v", got)
	}
	if got.Ref() != "本机钥匙串" {
		t.Errorf("ref = %q", got.Ref())
	}

	// Editing with an empty literal keeps the stored value.
	got.Description = "updated"
	if err := store.Save("ws1", got, ""); err != nil {
		t.Fatal(err)
	}
	stored, err := secrets.Get(SecretKey("ws1", "API_TOKEN"))
	if err != nil || string(stored) != "super-secret-value" {
		t.Fatalf("stored secret = %q, err = %v", stored, err)
	}
	got, _, _ = store.Get("ws1", "API_TOKEN")
	if got.Description != "updated" || !got.HasValue {
		t.Errorf("edited entry = %+v", got)
	}

	// Switching away from the vault removes the literal.
	got.Provider = ProviderHostEnv
	got.EnvVarName = "SOURCE_TOKEN"
	if err := store.Save("ws1", got, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(SecretKey("ws1", "API_TOKEN")); !errors.Is(err, credentials.ErrNotFound) {
		t.Errorf("vault value still present after switching provider: %v", err)
	}
	got, _, _ = store.Get("ws1", "API_TOKEN")
	if got.Provider != ProviderHostEnv || got.HasValue || got.Ref() != "$SOURCE_TOKEN" {
		t.Errorf("switched entry = %+v (ref %q)", got, got.Ref())
	}

	// A new vault entry needs a value.
	if err := store.Save("ws1", Entry{Name: "OTHER", Provider: ProviderVault}, ""); err == nil {
		t.Error("new vault entry without a literal should fail")
	}
}

func TestStoreDeleteRemovesEntryAndSecret(t *testing.T) {
	store := NewStore(t.TempDir(), &credentials.MemorySecrets{})
	if err := store.Save("ws1", Entry{Name: "TOKEN", Provider: ProviderVault}, "abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("ws1", "token"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get("ws1", "TOKEN"); ok {
		t.Error("entry still exists after Delete")
	}
	if _, err := store.Secrets.Get(SecretKey("ws1", "TOKEN")); !errors.Is(err, credentials.ErrNotFound) {
		t.Errorf("credential still exists: %v", err)
	}
	if err := store.Delete("ws1", "TOKEN"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete error = %v", err)
	}
}

func TestStorePreservesUnknownFieldsAndBacksUp(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir, &credentials.MemorySecrets{})
	if err := store.Save("ws1", Entry{Name: "FIRST", Provider: ProviderHostEnv, EnvVarName: "FIRST_SRC"}, ""); err != nil {
		t.Fatal(err)
	}
	// Add unknown fields at every level, as another version of the app might.
	raw, _ := os.ReadFile(store.Path)
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	top["futureTop"] = "keep-me"
	projects := top["projects"].(map[string]any)
	project := projects["ws1"].(map[string]any)
	project["futureProject"] = map[string]any{"x": 1}
	entries := project["secrets"].([]any)
	entries[0].(map[string]any)["futureEntry"] = "keep-me-too"
	project["secrets"] = entries
	b, _ := json.Marshal(top)
	if err := os.WriteFile(store.Path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("ws1", Entry{Name: "SECOND", Provider: ProviderHostEnv, EnvVarName: "SECOND_SRC"}, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(store.Path)
	if !strings.Contains(string(raw), "futureTop") || !strings.Contains(string(raw), "futureProject") || !strings.Contains(string(raw), "futureEntry") {
		t.Fatalf("unknown fields were dropped: %s", raw)
	}
	if _, err := os.Stat(store.Path + ".bak"); err != nil {
		t.Errorf("backup not written: %v", err)
	}
	// Deleting one entry keeps the other and the unknown fields.
	if err := store.Delete("ws1", "FIRST"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(store.Path)
	if !strings.Contains(string(raw), "futureProject") || !strings.Contains(string(raw), "SECOND") {
		t.Fatalf("delete dropped unrelated data: %s", raw)
	}
}

func TestRequiredDefaultsTrueWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir, &credentials.MemorySecrets{})
	body := `{"version":1,"projects":{"ws1":{"secrets":[{"name":"A","provider":"host-env","envVarName":"AAA"},{"name":"B","provider":"host-env","envVarName":"BBB","required":false}]}}}`
	if err := os.WriteFile(store.Path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := store.List("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].Required || list[1].Required {
		t.Fatalf("required defaults = %+v", list)
	}
}

func TestValidation(t *testing.T) {
	for _, bad := range []string{"", "lower-case", "1ABC", "A-B", "PATH", "ALCOVE_X", "DYLD_X"} {
		if _, err := ValidateName(bad); err == nil {
			t.Errorf("ValidateName(%q) should fail", bad)
		}
	}
	if n, err := ValidateName(" api_token "); err != nil || n != "API_TOKEN" {
		t.Errorf("ValidateName normalized = %q, %v", n, err)
	}
	bad := []Entry{
		{Name: "A", Provider: ProviderOnePassword, Reference: "file:///etc/passwd"},
		{Name: "A", Provider: ProviderOnePassword, Reference: "op://vault/item/{{ x }}"},
		{Name: "A", Provider: ProviderOnePassword, Reference: "op://vault/item/f\nx"},
		{Name: "A", Provider: ProviderAWS, SecretID: "-bad"},
		{Name: "A", Provider: ProviderAWS, SecretID: "ok", Region: "--evil"},
		{Name: "A", Provider: ProviderAWS, SecretID: "ok", Profile: "a b"},
		{Name: "A", Provider: ProviderHostEnv, EnvVarName: "bad-name"},
		{Name: "A", Provider: "unknown"},
		{Name: "A", Provider: ProviderHostEnv, EnvVarName: "OK", Stage: "deploy"},
	}
	for _, e := range bad {
		if _, err := Normalize(e); err == nil {
			t.Errorf("Normalize(%+v) should fail", e)
		}
	}
}

func TestEntryStageActivation(t *testing.T) {
	// Alcove has no separate build context: runtime is the only stage, and
	// legacy build-only entries are neither accepted nor injected.
	for _, stage := range []string{"", StageRuntime} {
		e := Entry{Stage: stage}
		if !e.ActiveFor(StageRuntime) || e.StageOf() != StageRuntime {
			t.Errorf("stage %q should be active at runtime", stage)
		}
	}
	for _, stage := range []string{"build", "both"} {
		e := Entry{Stage: stage}
		if e.ActiveFor(StageRuntime) || e.ActiveFor(stage) {
			t.Errorf("legacy stage %q activation unexpected", stage)
		}
		if _, err := Normalize(Entry{Name: "A", Provider: ProviderVault, Stage: stage}); err == nil {
			t.Errorf("Normalize should reject unsupported stage %q", stage)
		}
	}
}

func TestResolverProvidersStageAndReadiness(t *testing.T) {
	secrets := &credentials.MemorySecrets{}
	_ = secrets.Set(SecretKey("ws1", "VAULT"), []byte("vault-secret-value"))
	env := map[string]string{"HOST_API": "host-secret-value", "UNSET": ""}
	var calls int
	var mu sync.Mutex
	resolver := NewResolver(Options{
		Secrets: secrets,
		ReadHostEnv: func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok && v != ""
		},
		Run: func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return CommandResult{Stdout: []byte("aws-secret-value\n")}, nil
		},
	})
	entries := []Entry{
		{Name: "VAULT", Provider: ProviderVault, Required: true},
		{Name: "HOST", Provider: ProviderHostEnv, EnvVarName: "HOST_API", Required: true},
		{Name: "AWS", Provider: ProviderAWS, SecretID: "app/secret", Required: true},
		{Name: "BUILD_ONLY", Provider: ProviderHostEnv, EnvVarName: "UNSET", Stage: "build", Required: true},
	}
	res, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, false)
	if err != nil || !res.Ready {
		t.Fatalf("Resolve: ready=%v err=%v entries=%+v", res.Ready, err, res.Entries)
	}
	if res.Env["VAULT"] != "vault-secret-value" || res.Env["HOST"] != "host-secret-value" || res.Env["AWS"] != "aws-secret-value" {
		t.Fatalf("env = %+v", res.Env)
	}
	if _, ok := res.Env["BUILD_ONLY"]; ok {
		t.Error("build-only entry leaked into runtime env")
	}
	if !strings.Contains(resolver.Redact("a vault-secret-value b"), "«secret:VAULT»") {
		t.Errorf("resolved secret not remembered for redaction: %q", resolver.Redact("a vault-secret-value b"))
	}
	if res.Fingerprint() == "" {
		t.Error("fingerprint should not be empty")
	}

	// Required failure blocks readiness.
	if err := secrets.Delete(SecretKey("ws1", "VAULT")); err != nil {
		t.Fatal(err)
	}
	resolver.Invalidate("ws1")
	res, err = resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, true)
	if err == nil || res.Ready {
		t.Fatalf("missing required vault secret should fail: ready=%v err=%v", res.Ready, err)
	}
	if !strings.Contains(err.Error(), "VAULT") {
		t.Errorf("error should name the secret: %v", err)
	}

	// Optional failure does not block readiness.
	optional := []Entry{{Name: "OPT", Provider: ProviderHostEnv, EnvVarName: "UNSET", Required: false}}
	res, err = resolver.Resolve(context.Background(), "ws1", StageRuntime, "", optional, true)
	if err != nil || !res.Ready {
		t.Fatalf("optional failure blocked readiness: ready=%v err=%v", res.Ready, err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Status != "failed" {
		t.Errorf("optional check = %+v", res.Entries)
	}
	_ = calls
}

func TestResolverCachesAndInvalidates(t *testing.T) {
	now := time.Unix(1000, 0)
	var mu sync.Mutex
	runs := 0
	resolver := NewResolver(Options{
		Now:         func() time.Time { return now },
		CacheTTL:    time.Minute,
		ReadHostEnv: func(string) (string, bool) { return "", false },
		Run: func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
			mu.Lock()
			runs++
			mu.Unlock()
			return CommandResult{Stdout: []byte("cached-value")}, nil
		},
	})
	entries := []Entry{{Name: "TOKEN", Provider: ProviderAWS, SecretID: "secret/a", Required: true}}
	for i := 0; i < 2; i++ {
		if _, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, false); err != nil {
			t.Fatal(err)
		}
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1 (cache miss)", runs)
	}
	if _, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, true); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("fresh Resolve runs = %d, want 2", runs)
	}
	resolver.Invalidate("ws1")
	if _, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, false); err != nil {
		t.Fatal(err)
	}
	if runs != 3 {
		t.Fatalf("after Invalidate runs = %d, want 3", runs)
	}
	now = now.Add(2 * time.Minute)
	if _, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, false); err != nil {
		t.Fatal(err)
	}
	if runs != 4 {
		t.Fatalf("after TTL expiry runs = %d, want 4", runs)
	}
	// The in-memory cache is per workspace.
	if _, err := resolver.Resolve(context.Background(), "ws2", StageRuntime, "", entries, false); err != nil {
		t.Fatal(err)
	}
	if runs != 5 {
		t.Fatalf("other workspace runs = %d, want 5", runs)
	}
}

func TestResolverDoesNotCacheFailures(t *testing.T) {
	runs := 0
	resolver := NewResolver(Options{
		Run: func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
			runs++
			return CommandResult{Stderr: []byte("Denied"), ExitCode: 1}, nil
		},
	})
	entries := []Entry{{Name: "TOKEN", Provider: ProviderAWS, SecretID: "secret/a", Required: true}}
	for i := 0; i < 2; i++ {
		if _, err := resolver.Resolve(context.Background(), "ws1", StageRuntime, "", entries, false); err == nil {
			t.Fatal("expected required failure")
		}
	}
	if runs != 2 {
		t.Errorf("failed resolutions were cached: runs = %d", runs)
	}
}

func TestRedactLongestFirstAndThreshold(t *testing.T) {
	r := NewResolver(Options{})
	r.Remember("SHORT", "abcd")
	r.Remember("LONGER", "abcdefgh")
	r.Remember("TINY", "abc")
	out := r.Redact("x abcdefgh y abcd z abc")
	if strings.Contains(out, "abcdefgh") || strings.Contains(out, "abcd") {
		t.Fatalf("redaction left a secret: %q", out)
	}
	if strings.Contains(out, "«secret:TINY»") && strings.Contains(out, "z abc") {
		t.Errorf("unexpected tiny replacement: %q", out)
	}
	if !strings.Contains(out, "z abc") {
		t.Errorf("short values under four characters should not be remembered: %q", out)
	}
	again := r.Redact(out)
	if again != out {
		t.Errorf("redacting an already masked value changed it: %q -> %q", out, again)
	}
	r.Remember("PART", "abcd")
	r.Remember("FULL", "part-abcd-token")
	marker := r.Redact("«secret:PART» part-abcd-token")
	if marker != "«secret:PART» «secret:FULL»" {
		t.Errorf("marker or longest match broken: %q", marker)
	}
}

func TestAWSBatchIsolatesJSONKeyErrors(t *testing.T) {
	var calls int
	runner := func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
		if program != "aws" {
			t.Fatalf("program = %q", program)
		}
		calls++
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "--secret-id=app/creds") {
			t.Fatalf("unexpected args: %v", args)
		}
		return CommandResult{Stdout: []byte(`{"username":"alice","password":"pw-1234"}` + "\n")}, nil
	}
	entries := []Entry{
		{Name: "USER", Provider: ProviderAWS, SecretID: "app/creds", JSONKey: "username"},
		{Name: "MISSING", Provider: ProviderAWS, SecretID: "app/creds", JSONKey: "nope"},
		{Name: "PASS", Provider: ProviderAWS, SecretID: "app/creds", JSONKey: "password"},
	}
	out := resolveAWSBatch(context.Background(), runner, []awsQuery{
		{name: "USER", entry: entries[0], key: awsKey(entries[0])},
		{name: "MISSING", entry: entries[1], key: awsKey(entries[1])},
		{name: "PASS", entry: entries[2], key: awsKey(entries[2])},
	})
	if calls != 1 {
		t.Errorf("same secret fetched %d times, want once", calls)
	}
	if out["USER"].err != nil || out["USER"].value != "alice" {
		t.Errorf("USER = %+v", out["USER"])
	}
	if out["PASS"].err != nil || out["PASS"].value != "pw-1234" {
		t.Errorf("PASS = %+v", out["PASS"])
	}
	if out["MISSING"].err == nil || !strings.Contains(out["MISSING"].err.Error(), "nope") {
		t.Errorf("MISSING = %+v", out["MISSING"])
	}
}

func TestOnePasswordBatchAndValidation(t *testing.T) {
	var calls int
	runner := func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
		calls++
		if program != "op" {
			t.Fatalf("program = %q", program)
		}
		if len(args) > 0 && args[0] == "--cache=false" && args[1] == "inject" {
			path := ""
			for i, a := range args {
				if a == "-i" && i+1 < len(args) {
					path = args[i+1]
				}
			}
			tpl, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("template: %v", err)
			}
			s := string(tpl)
			start := strings.Index(s, "{{ ")
			firstEnd := strings.Index(s[start:], "}}")
			delimStart := start + firstEnd + 2
			next := strings.Index(s[delimStart:], "{{ ")
			delim := s[delimStart : delimStart+next]
			vals := map[string]string{
				"op://Vault/Item/user": "alice",
				"op://Vault/Item/pass": "pw-1234",
			}
			var b strings.Builder
			rest := s
			for {
				open := strings.Index(rest, "{{ ")
				if open < 0 {
					break
				}
				rest = rest[open+3:]
				close := strings.Index(rest, " }}")
				if close < 0 {
					break
				}
				ref := rest[:close]
				rest = rest[close+3:]
				b.WriteString(vals[ref])
				b.WriteString(delim)
			}
			return CommandResult{Stdout: []byte(b.String())}, nil
		}
		return CommandResult{Stdout: []byte("single-value")}, nil
	}
	out := resolveOnePasswordBatch(context.Background(), runner, []Entry{
		{Name: "USER", Provider: ProviderOnePassword, Reference: "op://Vault/Item/user"},
		{Name: "PASS", Provider: ProviderOnePassword, Reference: "op://Vault/Item/pass"},
		{Name: "BAD", Provider: ProviderOnePassword, Reference: "file:///x"},
	})
	if out["USER"].err != nil || out["USER"].value != "alice" {
		t.Errorf("USER = %+v", out["USER"])
	}
	if out["PASS"].err != nil || out["PASS"].value != "pw-1234" {
		t.Errorf("PASS = %+v", out["PASS"])
	}
	if out["BAD"].err == nil {
		t.Errorf("invalid op:// reference should fail without running op")
	}
	if calls != 1 {
		t.Errorf("op injected %d times, want 1 batched call", calls)
	}

	// A single reference reads directly.
	calls = 0
	out = resolveOnePasswordBatch(context.Background(), runner, []Entry{
		{Name: "ONE", Provider: ProviderOnePassword, Reference: "op://Vault/Item/one"},
	})
	if out["ONE"].err != nil || out["ONE"].value != "single-value" || calls != 1 {
		t.Errorf("single = %+v calls=%d", out["ONE"], calls)
	}
}

func TestFingerprintStableAndChanges(t *testing.T) {
	r1 := Result{Env: map[string]string{"A": "1", "B": "2"}}
	r2 := Result{Env: map[string]string{"B": "2", "A": "1"}}
	if r1.Fingerprint() == "" || r1.Fingerprint() != r2.Fingerprint() {
		t.Errorf("fingerprint not stable: %q vs %q", r1.Fingerprint(), r2.Fingerprint())
	}
	r3 := Result{Env: map[string]string{"A": "1", "B": "3"}}
	if r1.Fingerprint() == r3.Fingerprint() {
		t.Error("fingerprint did not change with a value")
	}
	if (Result{}).Fingerprint() != "" {
		t.Error("empty env should have empty fingerprint")
	}
}
