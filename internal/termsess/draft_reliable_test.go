package termsess

import (
	"testing"
	"time"
)

func TestDraftEscClears(t *testing.T) {
	for _, esc := range []string{"\x1b", "\x1b[27u"} {
		var d Draft
		d.Write([]byte("\x1b[A"))
		d.Write([]byte(esc))
		if d.Held() {
			t.Fatalf("%q after an arrow left a draft", esc)
		}
		// Agents keep what was typed: mail must go on waiting.
		d.Write([]byte("abc"))
		d.Write([]byte(esc))
		if !d.Held() {
			t.Fatalf("%q dropped typed text", esc)
		}
	}
}

func TestDraftIgnoresArrowsOnAltScreen(t *testing.T) {
	var d Draft
	d.Output([]byte("\x1b[?1049h"))
	d.Write([]byte("\x1b[A"))
	d.Write([]byte("\x1b[B"))
	if d.Held() {
		t.Fatal("arrows on the alternate screen count as a draft")
	}
	d.Output([]byte("\x1b[?1049l"))
	d.Write([]byte("\x1b[A"))
	if !d.Held() {
		t.Fatal("an arrow on the main screen is no draft")
	}

	// The mode sequence may be cut across output pieces.
	var split Draft
	split.Output([]byte("\x1b[?104"))
	split.Output([]byte("9h"))
	split.Write([]byte("\x1b[A"))
	if split.Held() {
		t.Fatal("a split alternate-screen sequence was missed")
	}

	// Typed text still counts on the alternate screen.
	var typed Draft
	typed.Output([]byte("\x1b[?1049h"))
	typed.Write([]byte("abc"))
	if !typed.Held() {
		t.Fatal("typed text on the alternate screen is no draft")
	}

	if !AltScreen([]byte("\x1b[?12h\x1b[?1049h\x1b[3g")) || AltScreen([]byte("\x1b[?12h\x1b[3g")) {
		t.Fatal("snapshot alternate screen not read")
	}
}

func TestDraftAltQuery(t *testing.T) {
	var d Draft
	alt := true
	d.SetAltQuery(func() bool { return alt })
	d.Write([]byte("\x1b[A"))
	if d.Held() {
		t.Fatal("arrow in the alternate screen counted")
	}
	alt = false
	d.Write([]byte("\x1b[A"))
	if !d.Held() {
		t.Fatal("arrow on the main screen not counted")
	}
}

func TestDraftMoveExpires(t *testing.T) {
	now := time.Unix(0, 0)
	clock := func() time.Time { return now }

	var d Draft
	d.clock = clock
	d.Write([]byte("\x1b[A"))
	if !d.Held() {
		t.Fatal("arrow not held")
	}
	now = now.Add(draftMoveTTL - time.Second)
	if !d.Held() {
		t.Fatal("expired before its time")
	}
	now = now.Add(2 * time.Second)
	if d.Held() {
		t.Fatal("a moved-only draft did not expire")
	}

	now = time.Unix(0, 0)
	var typed Draft
	typed.clock = clock
	typed.Write([]byte("abc"))
	now = now.Add(24 * time.Hour)
	if !typed.Held() {
		t.Fatal("typed text expired")
	}

	now = time.Unix(0, 0)
	var both Draft
	both.clock = clock
	both.Write([]byte("\x1b[A"))
	both.Write([]byte("abc"))
	now = now.Add(24 * time.Hour)
	if !both.Held() {
		t.Fatal("typed text after an arrow expired")
	}
}
