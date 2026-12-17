package update

import (
	"testing"
	"time"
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
	// Missing release date -> ready immediately so updates are never stuck forever.
	if ready, _ := ReleaseDelayStatus(&Release{Version: "0.2.0"}, 7, pub); !ready {
		t.Fatal("zero release date should be ready")
	}
}
