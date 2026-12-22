package update

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/netproxy"
)

func TestUpdatePolicyNormalization(t *testing.T) {
	if got := NormalizeChannel(""); got != ChannelStable {
		t.Fatalf("empty channel: %q", got)
	}
	if got := NormalizeChannel("prerelease"); got != ChannelPrerelease {
		t.Fatalf("prerelease channel: %q", got)
	}
	if got := NormalizeChannel("rc"); got != ChannelPrerelease {
		t.Fatalf("rc alias: %q", got)
	}

	if got := NormalizeMode("", false); got != ModeAuto {
		t.Fatalf("default mode: %q", got)
	}
	if got := NormalizeMode("", true); got != ModeNotify {
		t.Fatalf("legacy manual mode: %q", got)
	}
	if got := NormalizeMode("off", false); got != ModeOff {
		t.Fatalf("off mode: %q", got)
	}

	if got := NormalizeDelayDays(-5); got != 0 {
		t.Fatalf("negative delay: %d", got)
	}
	if got := NormalizeDelayDays(120); got != MaxDelayDays {
		t.Fatalf("capped delay: %d", got)
	}
	if got := NormalizeDelayDays(7); got != 7 {
		t.Fatalf("valid delay: %d", got)
	}
}

func TestReleaseDelayStatus(t *testing.T) {
	pub := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rel := &Release{Version: "0.2.0", Date: pub}

	// No delay -> ready immediately.
	if ready, _ := ReleaseDelayStatus(rel, 0, pub); !ready {
		t.Fatal("0 day delay should be ready immediately")
	}
	// 3 day delay: after 2 days not ready, after 3 days ready.
	ready, avail := ReleaseDelayStatus(rel, 3, pub.Add(48*time.Hour))
	if ready {
		t.Fatal("2 days into 3-day delay should not be ready")
	}
	if !avail.Equal(pub.Add(72 * time.Hour)) {
		t.Fatalf("availableAt = %v", avail)
	}
	if ready, _ := ReleaseDelayStatus(rel, 3, pub.Add(72*time.Hour)); !ready {
		t.Fatal("at 72h should be ready")
	}
	// Nobody knows how old a release without a date is: it waits.
	if ready, at := ReleaseDelayStatus(&Release{Version: "0.2.0"}, 7, pub); ready || !at.IsZero() {
		t.Fatalf("undated release: ready %v at %v", ready, at)
	}
}

// With a delay the feed is read through the system's proxy too, as mygo
// reads it without one; http.DefaultClient knows only the environment's.
func TestAgedUsesTheSystemProxy(t *testing.T) {
	if c := (&Aged{}).client(); c.Transport != netproxy.Transport() {
		t.Fatalf("transport %v", c.Transport)
	}
	own := &http.Client{}
	if (&Aged{Client: own}).client() != own {
		t.Fatal("the given client is not used")
	}
}

// A release every other day and a delay of a week: the one offered is the
// newest that is a week old, and the one held back is the newest of all.
func TestAgedPicksTheNewestOldEnough(t *testing.T) {
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if !strings.HasPrefix(r.URL.Path, "/repos/") {
			io.WriteString(w, `{"version":"manifest of `+r.URL.Path+`"}`)
			return
		}
		var list []map[string]any
		add := func(tag string, days int, more map[string]any) {
			m := map[string]any{"tag_name": tag, "published_at": now.AddDate(0, 0, -days), "body": "- 说明"}
			for k, v := range more {
				m[k] = v
			}
			list = append(list, m)
		}
		add("v0.3.0-rc.1", 1, map[string]any{"prerelease": true})
		add("v0.2.10", 2, nil)
		add("v0.2.9", 6, nil)
		add("v0.2.8", 8, nil)
		add("v0.2.11-rc.1", 9, map[string]any{"prerelease": true})
		add("v0.2.7", 10, nil)
		add("v0.9.0", 20, map[string]any{"draft": true})
		add("nightly", 20, nil)
		json.NewEncoder(w).Encode(list)
	}))
	defer srv.Close()
	get := func(pre bool, age time.Duration) (string, *Release, error) {
		a := &Aged{MinAge: age, API: srv.URL, Web: srv.URL, Target: "darwin-arm64", Now: func() time.Time { return now }}
		body, err := a.Manifest(t.Context(), pre)
		if err != nil {
			return "", a.Held, err
		}
		defer body.Close()
		b, _ := io.ReadAll(body)
		return string(b), a.Held, nil
	}
	week := 7 * 24 * time.Hour
	for _, c := range []struct {
		pre       bool
		tag, held string
	}{{false, "v0.2.8", "0.2.10"}, {true, "v0.2.11-rc.1", "0.3.0-rc.1"}} {
		got, held, err := get(c.pre, week)
		if err != nil || !strings.Contains(got, "/releases/download/"+c.tag+"/update-darwin-arm64.json") {
			t.Fatalf("prereleases %v: %q, %v", c.pre, got, err)
		}
		if held == nil || held.Version != c.held {
			t.Fatalf("prereleases %v: held %+v", c.pre, held)
		}
	}
	if _, held, err := get(false, 90*24*time.Hour); !errors.Is(err, errNoneAged) || held == nil || held.Version != "0.2.10" {
		t.Fatalf("all too young: held %+v, %v", held, err)
	}
}
