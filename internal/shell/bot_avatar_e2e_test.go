package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// Both menu paths must persist the rendered character and switching back to
// Flat must replace it, and a new colour must keep the style. A rejected selection must leave the saved face intact.
func TestBotPlushAvatarEndToEnd(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.contacts) > 0 })
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })

	choose := func(menu, item, want string) {
		t.Helper()
		if err := tt.Click("换头像"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		r, ok := tt.Find(menu)
		if !ok {
			t.Fatalf("missing %s: %v", menu, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if err := tt.Click(item); err != nil {
			t.Fatalf("%v: %v", err, tt.Texts())
		}
		var notice string
		until(t, tt, s, func() bool {
			notice = s.notice
			ct, ok := s.contact(s.page)
			return notice != "" || (ok && !s.bots.loading && ct.Avatar == want)
		})
		if notice != "" {
			t.Fatal(notice)
		}
		b, err := s.App.Bots.Get("maker")
		if err != nil || b.Avatar != want {
			t.Fatalf("saved avatar = %q, want %q, err = %v", b.Avatar, want, err)
		}
	}

	const nexo = "bloub:plush/nexo"
	choose("Plush character", "Nexo", nexo)
	if err := s.App.SetBotAvatar("maker", "bloub:plush/unknown", ""); err == nil {
		t.Fatal("accepted an unknown plush character")
	}
	if b, err := s.App.Bots.Get("maker"); err != nil || b.Avatar != nexo {
		t.Fatalf("invalid selection changed the avatar: %q, %v", b.Avatar, err)
	}
	choose("Style", "Flat", "flat:crystal/amethyst")
	choose("颜色", "翠绿", "flat:crystal/jade")
	choose("Style", "Plush", "stone:crystal/jade")
	choose("颜色", "湛蓝", "stone:crystal/lapis")
	choose("Plush character", "Nexo", nexo)
	tt.Move(-10, -10)
	shot(t, tt, "bot-plush-nexo")
}

// Every bot is a plush in its own colour until its owner asks for Flat, and
// the dye leaves the eyes white.
func TestPlushIsTheDefaultFace(t *testing.T) {
	frames, crop := plushFrames()
	if len(frames) != 24 || crop.Dx() != crop.Dy() || crop.Empty() {
		t.Fatalf("%d frames cropped to %v", len(frames), crop)
	}
	own, blue := dyePlush(frames["idle-0"], crop, ""), dyePlush(frames["idle-0"], crop, "#3b93f0")
	fur, eyes := 0, 0
	for i := 0; i < len(own.Pix); i += 4 {
		r, g, b, a := own.Pix[i], own.Pix[i+1], own.Pix[i+2], own.Pix[i+3]
		switch {
		case a < 200:
		case r > 180 && b < 60:
			if fur++; blue.Pix[i+2] <= blue.Pix[i] {
				t.Fatal("fur kept its orange")
			}
		case r > 225 && g > 225 && b > 215:
			if eyes++; blue.Pix[i] < 200 {
				t.Fatal("the dye ran into the eyes")
			}
		}
	}
	if fur == 0 || eyes == 0 {
		t.Fatalf("found %d of fur, %d of eyes", fur, eyes)
	}
	seen := map[string]string{}
	for id := range localAgentColours {
		co := botFaceOf(app.Contact{ID: id, Source: bots.SourceLocalAgent, Avatar: app.LocalAgentAvatarPrefix + id}).Colour
		if seen[co] != "" {
			t.Errorf("%s and %s are both %s", id, seen[co], co)
		}
		seen[co] = id
	}
}
