package board

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNeedsValidateDedupeAndCycles(t *testing.T) {
	cards := []Card{
		{ID: "a", State: Done},
		{ID: "b", State: Queued, Needs: []string{"a"}},
	}
	got, err := CheckNeeds("c", []string{"a", "a", "b"}, cards)
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got, err)
	}
	if _, err := CheckNeeds("c", []string{"missing"}, cards); err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "不在本机") {
		t.Fatal(err)
	}
	if _, err := CheckNeeds("c", []string{"c"}, cards); err == nil || !strings.Contains(err.Error(), "环") || !strings.Contains(err.Error(), "c") {
		t.Fatal(err)
	}
	cards = append(cards, Card{ID: "d", Needs: []string{"c"}})
	if _, err := CheckNeeds("c", []string{"b", "d"}, cards); err == nil || !strings.Contains(err.Error(), "环") || !strings.Contains(err.Error(), "d") || !strings.Contains(err.Error(), "c") {
		t.Fatal(err)
	}
	many := make([]string, 0, MaxNeeds+1)
	for i := range MaxNeeds + 1 {
		id := string(rune('e' + i))
		cards = append(cards, Card{ID: id, State: Done})
		many = append(many, id)
	}
	if _, err := CheckNeeds("z", many, cards); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatal(err)
	}
}

func TestUserWordsAssignmentAndChecks(t *testing.T) {
	c := Card{Body: "做", DoneMeans: "通过", UserWords: "原话"}
	body := c.Assignment().Body
	if !strings.Contains(body, "完成标准\n通过\n\n用户原话\n原话") {
		t.Fatal(body)
	}
	if CheckUserWords(strings.Repeat("x", MaxUserWords+1)) == nil {
		t.Fatal("oversized user words accepted")
	}
	for i := range MaxChecks {
		if err := c.AddCheck(Check{By: "index", Verdict: CheckPass, At: time.Unix(int64(i), 0)}); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := c.AddCheck(Check{By: "index", Verdict: CheckAsk}); err == nil {
		t.Fatal("accepted past MaxChecks")
	}
	if err := c.AddCheck(Check{By: "index", Verdict: "nah"}); err == nil {
		t.Fatal("unknown verdict accepted")
	}
}

func TestOldCardsJSONRoundTripKeepsNewFieldsOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.json")
	old := `[{"id":"old","title":"旧卡","assignee":"code","home":"me","origin":"me","state":"queued","createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}]`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Path: path}
	c, err := s.Get("old")
	if err != nil || c.UserWords != "" || c.Needs != nil || c.Checker != "" || c.Checks != nil {
		t.Fatal(c, err)
	}
	if _, err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"userWords", "needs", "checker", "checks", "checkAt"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("old card gained %s: %s", key, raw)
		}
	}
	// New fields survive a save and load.
	c.UserWords, c.Needs, c.Checker = "原话", []string{"a"}, "index"
	if err := c.AddCheck(Check{By: "index", Verdict: CheckPass, Note: "好", At: time.Unix(1, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	reopened := &Store{Path: path}
	got, err := reopened.Get("old")
	if err != nil || got.UserWords != "原话" || !slices.Equal(got.Needs, []string{"a"}) || got.Checker != "index" || len(got.Checks) != 1 || got.Checks[0].Verdict != CheckPass {
		t.Fatalf("%+v %v", got, err)
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 1 {
		t.Fatal(err)
	}
}
