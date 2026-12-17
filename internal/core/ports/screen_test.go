package ports

import "testing"

func TestScreenURLsGivesOnlyNewlyPrinted(t *testing.T) {
	var u ScreenURLs
	feed := func(what, text, want string) {
		t.Helper()
		if got := u.Feed(text); got != want {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	feed("nothing yet", "$ npm run dev", "")
	// The screen's text ends without a line break even when the cursor is on
	// the next line: the address counts once it stays.
	feed("still being written", "$ npm run dev\nLocal: http://localhost:51", "")
	feed("written on", "$ npm run dev\nLocal: http://localhost:5173/", "")
	feed("stayed", "$ npm run dev\nLocal: http://localhost:5173/", "http://localhost:5173/\n")
	feed("unchanged", "$ npm run dev\nLocal: http://localhost:5173/", "")
	feed("more output", "$ npm run dev\nLocal: http://localhost:5173/\nready", "")
	// A full redraw and a scrolled-off top keep the same addresses.
	feed("redrawn", "vite v7\nLocal: http://localhost:5173/\nhmr update", "")
	feed("scrolled", "Local: http://localhost:5173/\nhmr update\nhmr update", "")
	feed("printed again", "Local: http://localhost:5173/\n^C\nLocal: http://localhost:5173/\nready", "http://localhost:5173/\n")
	feed("another", "Local: http://localhost:5173/\n^C\nLocal: http://localhost:5173/\nApi: https://api.test:8443\nok", "https://api.test:8443\n")
}

func TestScreenURLsLastLineRedrawnStaysQuiet(t *testing.T) {
	var u ScreenURLs
	u.Feed("a\nhttp://localhost:3000")
	if got := u.Feed("a\nhttp://localhost:3000"); got == "" {
		t.Fatal("the address was never given")
	}
	for _, text := range []string{"b\nhttp://localhost:3000", "b\nhttp://localhost:3000", "c\nhttp://localhost:3000", "c\nhttp://localhost:3000"} {
		if got := u.Feed(text); got != "" {
			t.Fatalf("redrawing %q gave %q again", text, got)
		}
	}
}
