package shell

import "testing"

// Both menu paths must persist the rendered character and switching back to
// Flat must replace it. A rejected selection must leave the saved face intact.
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
	choose("Style", "Plush", nexo)
	if err := s.App.SetBotAvatar("maker", "bloub:plush/unknown", ""); err == nil {
		t.Fatal("accepted an unknown plush character")
	}
	if b, err := s.App.Bots.Get("maker"); err != nil || b.Avatar != nexo {
		t.Fatalf("invalid selection changed the avatar: %q, %v", b.Avatar, err)
	}
	choose("Style", "Flat", "stone:crystal/amethyst")
	choose("Plush character", "Nexo", nexo)
	tt.Move(-10, -10)
	shot(t, tt, "bot-plush-nexo")
}
