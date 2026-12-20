package shell

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func TestHiddenQuotaIsNotQueried(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabLook
	s.cli.cfg = cliusage.Config{Hidden: map[string]bool{"额度": true}}
	s.cli.refreshing, s.cli.nextQuery = false, time.Time{}
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	asked := !s.cli.nextQuery.IsZero()
	s.cli.cfg.Hidden = nil
	s.mu.Unlock()
	if asked {
		t.Fatal("a hidden quota is queried")
	}
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli.nextQuery.IsZero() {
		t.Fatal("a shown quota is not")
	}
}

// A page taller than the window must not push the status bar out of it.
func TestStatusBarStaysInTheWindow(t *testing.T) {
	s, tt := quotaTestShell(t)
	s.App.CLI.Transport = cliOfflineTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	for _, h := range []int{600, 800} {
		tt.SetSize(1100, h)
		for tab := range s.settingsTabs() {
			s.mu.Lock()
			s.page, s.prefs.tab = PageSettings, tab
			s.mu.Unlock()
			tt.Frame()
			tt.Frame()
			r, ok := tt.Find("防睡眠关")
			if !ok || r.H < 20 || r.Y+r.H > float32(h) { // clipped away, it has no height
				t.Errorf("window %d, settings page %d: the bar is at %v (%v)", h, tab, r, ok)
			}
		}
	}
}
