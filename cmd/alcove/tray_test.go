package main

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestTrayIconOnlyHiddenWhereTheDockRemains(t *testing.T) {
	hide := app.WindowPresence{HideMenuBarIcon: true}
	if trayWanted("darwin", hide) || !trayWanted("windows", hide) || !trayWanted("darwin", app.WindowPresence{}) {
		t.Fatal("wrong")
	}
}

func TestPresenceSetsTheAppIconOnce(t *testing.T) {
	var icons [][]byte
	b := &background{setIcon: func(png []byte) error { icons = append(icons, png); return nil }}
	b.apply(app.WindowPresence{})
	if len(icons) != 0 {
		t.Fatal("the default icon was set")
	}
	b.apply(app.WindowPresence{AppIcon: "light"})
	b.apply(app.WindowPresence{AppIcon: "light", CloseQuits: true})
	if len(icons) != 1 || len(icons[0]) == 0 || !b.presence.CloseQuits {
		t.Fatalf("icons set %d times", len(icons))
	}
}
