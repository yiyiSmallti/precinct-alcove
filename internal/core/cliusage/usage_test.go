package cliusage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAccountBackupAndStaleSelection(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "accounts.json"), Secrets: &credentials.MemorySecrets{}}
	put(t, s.Path, `{"future":42}`)
	token := strings.Repeat("token", 1200)
	for _, label := range []string{"one", "two"} {
		if err := s.Add(Codex, label, label, token); err != nil {
			t.Fatal(err)
		}
	}
	c, err := s.Read()
	if err != nil || len(c.Accounts) != 2 || c.AutoSwitch || c.Resume {
		t.Fatal(err, c)
	}
	a, b := c.Accounts[0], c.Accounts[1]
	if got, err := s.Token(a); err != nil || got != token {
		t.Fatal("token round trip")
	}
	if err = s.Switch(Codex, "", a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = s.Switch(Codex, a.ID, b.ID, true); err == nil {
		t.Fatal("automatic switch enabled by default")
	}
	if err = s.Switch(Codex, a.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = s.Switch(Codex, a.ID, "", false); err == nil {
		t.Fatal("stale switch")
	}
	for suffix, id := range map[string]string{"": b.ID, ".bak": a.ID} {
		raw, _ := os.ReadFile(s.Path + suffix)
		if strings.Contains(string(raw), "token") || !strings.Contains(string(raw), `"future": 42`) || !strings.Contains(string(raw), `"Codex": "`+id+`"`) {
			t.Fatal("bad metadata or backup")
		}
	}
	if s.Remove(b) == nil || s.Remove(a) != nil {
		t.Fatal("removal guard")
	}
	if _, err = s.Secrets.Get(a.key(0)); err == nil {
		t.Fatal("secret retained")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestQuotaAndSwitch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local" {
			t.Error("auth")
		}
		if r.Header.Get("ChatGPT-Account-Id") == "id" {
			w.Write([]byte(`{"rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_after_seconds":600},"secondary_window":{"used_percent":99,"reset_after_seconds":500}}}`))
		} else if r.Header.Get("anthropic-beta") != "" {
			w.Write([]byte(`{"five_hour":{"utilization":100,"resets_at":"2099-01-02T00:00:00Z"},"seven_day":{"utilization":100,"resets_at":"2099-01-03T00:00:00Z"}}`))
		} else {
			t.Error("missing header")
		}
	}))
	defer srv.Close()
	tr := transport(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = "http"
		r.URL.Host = srv.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(r)
	})
	a := Account{ID: "a", Provider: Codex, AccountID: "id"}
	b := Account{ID: "b", Provider: Codex}
	r := query(context.Background(), tr, a, "local")
	if len(r.Windows) != 2 || r.Windows[0].Label != "5 小时" {
		t.Fatal(r)
	}
	now := time.Now()
	c := Config{Accounts: []Account{a, b}, Active: map[string]string{Codex: a.ID}, AutoSwitch: true}
	if c.Alternative(a, map[string]Reading{"b": r}, now) != b.ID || c.Alternative(a, map[string]Reading{"b": r}, now.Add(time.Hour)) != "" {
		t.Fatal("candidate freshness")
	}
	r = query(context.Background(), tr, Account{Provider: Claude}, "local")
	if full, at := r.Exhausted(now); !full || at.UTC().Day() != 3 {
		t.Fatal(r)
	}
	if c.Alternative(a, map[string]Reading{"b": r}, now) != "" {
		t.Fatal("exhausted candidate")
	}
	if LimitError("connection lost") || !LimitError("You've hit your usage limit") {
		t.Fatal("detection")
	}
}

func TestLogsAndPrices(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "projects", "p", "a.jsonl"), `{"type":"assistant","sessionId":"s","cwd":"/a","requestId":"r","message":{"id":"m","model":"claude-sonnet-4-6","usage":{"input_tokens":50}}}
{"type":"assistant","sessionId":"s","cwd":"/a","requestId":"r","message":{"id":"m","model":"claude-sonnet-4-6","usage":{"input_tokens":50,"output_tokens":10,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":10}}}}
broken`)
	put(t, filepath.Join(d, "archived_sessions", "rollout.jsonl"), `{"type":"session_meta","payload":{"id":"c","cwd":"/b"}}
{"type":"turn_context","payload":{"model":"gpt-5.5"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":20,"output_tokens":5,"reasoning_output_tokens":3}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":20,"output_tokens":5,"reasoning_output_tokens":3}}}}
{"type":"turn_context","payload":{"model":"future"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":120,"cached_input_tokens":20,"output_tokens":5}}}}`)
	rep := Scan(d, d, nil)
	if rep.Total.Tokens != 195 || rep.Total.Unpriced != 20 || rep.Total.Read != 20 || rep.Skipped != 1 || len(rep.Sessions) != 2 || len(rep.Models) != 3 || rep.Projects[0].Name != "/b" || rep.Total.USD < 0.00091999 || rep.Total.USD > 0.00092001 {
		t.Fatal(rep)
	}
	path := filepath.Join(d, "prices.json")
	if err := SetPrice(path, "future", Rates{Input: 1}); err != nil {
		t.Fatal(err)
	}
	prices, err := ReadPrices(path)
	if err != nil || Scan(d, d, prices).Total.Unpriced != 0 {
		t.Fatal(err)
	}
	if r, _ := prices.Lookup("gpt-5.5", 272001); r.Input != 10 {
		t.Fatal(r)
	}
}

func TestLogsCodexCompactionAndFork(t *testing.T) {
	d := t.TempDir()
	for _, session := range []string{"original", "copy"} {
		put(t, filepath.Join(d, "sessions", session+".jsonl"), `{"type":"session_meta","payload":{"id":"`+session+`","model":"gpt-5.5"}}
{"timestamp":"1","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000},"last_token_usage":{"input_tokens":50}}}}
{"timestamp":"2","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":999},"last_token_usage":{"input_tokens":5}}}}
{"timestamp":"3","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":20},"last_token_usage":{"input_tokens":18}}}}
{"timestamp":"4","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":30}}}}`)
	}
	if rep := Scan("", d, nil); rep.Total.Tokens != 78 {
		t.Fatal(rep)
	}
}

func TestQuotaReadOnlyProviders(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		provider, body string
		used           float64
	}{
		{"Gemini", `{"buckets":[{"modelId":"gemini","remainingFraction":0.75,"resetTime":"2099-01-02T00:00:00Z"}]}`, 25},
		{"Grok", `{"config":{"creditUsagePercent":30,"currentPeriod":{"end":"2099-01-02T00:00:00Z"}}}`, 30},
		{"Z.ai", `{"data":{"limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"usage":1000,"currentValue":250,"nextResetTime":1700000060000}]}}`, 25},
		{"智谱", `{"data":{"limits":[{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":14,"nextResetTime":1800000060000}]}}`, 14},
		{"Kimi", `{"limits":[{"window":{"duration":"5","timeUnit":"HOUR"},"detail":{"limit":"20","remaining":"5","resetTime":"2099-01-02T00:00:00Z"}}]}`, 75},
		{"OpenCode Go", `{"usage":{"rolling":{"percent":7,"resetsAt":"2099-01-02T00:00:00Z"}}}`, 7},
		{"MiniMax 国内", `{"model_remains":[{"model_name":"general","current_interval_remaining_percent":60,"end_time":1900000000000}]}`, 40},
		{"MiniMax", `{"model_remains":[{"model_name":"general","current_weekly_remaining_percent":"12","weekly_remains_time":1200000}]}`, 88},
		{"Copilot", `{"quota_reset_date":"2099-01-02","quota_snapshots":{"chat":{"percent_remaining":80},"completions":{"entitlement":0,"percent_remaining":0}}}`, 20},
	} {
		r := parseMeters(tc.provider, []byte(tc.body), now)
		if len(r.Windows) != 1 || r.Windows[0].Used != tc.used || !r.Windows[0].Reset.After(now) {
			t.Fatal(tc.provider, r)
		}
	}
	balance := parseMeters("DeepSeek", []byte(`{"balance_infos":[{"currency":"CNY","total_balance":"12.50"}]}`), now)
	if balance.Balance != "余额 12.5000 CNY" {
		t.Fatal(balance)
	}
	if r := parseMeters("Kimi", []byte(`{"usage":{"limit":0}}`), now); r.Problem == "" {
		t.Fatal(r)
	}
}
