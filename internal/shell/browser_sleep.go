package shell

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// Tabs nobody has looked at for the hours the settings say give their page's
// memory back. The address stays, with the history and forms where the
// system can save them, and the page loads again when its tab shows.

// sleepingPage is what is kept of such a page, in memory only.
type sleepingPage struct {
	url, title    string
	label         string
	state         []byte
	zoom          int
	width, height int
	waking        bool // its tab shows, and its page is being made
}

// sleeping is the page asleep under key, nil when none.
func (s *Shell) sleeping(key string) *sleepingPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asleep[key]
}

// wakeWeb gives a new page the zoom of the settings, or what p kept of it.
// Called under s.mu.
func (s *Shell) wakeWeb(key string, tab *browserTab, p *sleepingPage) {
	delete(s.asleep, key)
	if p == nil {
		tab.zoom = s.browserOpts().PageZoom()
		return
	}
	tab.url, tab.address, tab.title, tab.label = p.url, shownURL(p.url), p.title, p.label
	tab.zoom, tab.width, tab.height = p.zoom, p.width, p.height
}

// watchSleep looks for pages to put to sleep until Alcove quits.
func (s *Shell) watchSleep() {
	for range time.Tick(time.Minute) {
		if s.quitting.Load() {
			return
		}
		s.sleepPages(time.Now())
	}
}

// idlePage is a page to put to sleep.
type idlePage struct {
	ws, id string
	tab    *browserTab
}

// idlePages are the pages out of sight for the hours set. Called under s.mu.
func (s *Shell) idlePages(now time.Time) []idlePage {
	hours := s.browserOpts().SleepHours
	var idle []idlePage
	look := func(ws, id string, t *browserTab) {
		v, _ := s.webOwner(ws)
		if t.seenAt.IsZero() || v != nil && s.webShowing(v, t) {
			t.seenAt = now
			return
		}
		if hours > 0 && now.Sub(t.seenAt) >= time.Duration(hours)*time.Hour && s.maySleep(t) {
			idle = append(idle, idlePage{ws, id, t})
		}
	}
	for ws, t := range s.browsers {
		look(ws, "web", t)
	}
	for key, t := range s.extraWeb {
		ws, id, _ := strings.Cut(key, "|")
		look(ws, id, t)
	}
	return idle
}

// maySleep reports whether nothing of t is lost with its page: it is an
// ordinary page the Agent has not worked in, and no file is coming.
func (s *Shell) maySleep(t *browserTab) bool {
	if !isWebPage(t.url) || t.preview || t.held || t.recording || t.busy || t.designStarted || t.window != nil || !t.agentAt.IsZero() {
		return false
	}
	for _, d := range t.profile.downloads {
		if !d.done && (d.status == "正在下载" || d.status == tx("等待确认")) {
			return false
		}
	}
	return true
}

// unsavedScript is whether the user typed anything into the page.
const unsavedScript = `JSON.stringify([...document.querySelectorAll('input,textarea,[contenteditable=""],[contenteditable=true]')].some(e=>
e.isContentEditable?e.contains(document.activeElement)||e.textContent.trim()!=='':
['checkbox','radio'].includes(e.type)?e.checked!==e.defaultChecked:
!['hidden','submit','button','reset','image'].includes(e.type)&&e.value!==e.defaultValue))`

// quietPage reports whether page plays, captures and holds nothing, and what
// brings it back.
func quietPage(page *mygo.Page) (state []byte, ok bool) {
	if page.IsLoading() || page.IsAudible() || page.CaptureState(mygo.CaptureCamera) != mygo.CaptureNone ||
		page.CaptureState(mygo.CaptureMicrophone) != mygo.CaptureNone || page.CaptureState(mygo.CaptureDisplay) != mygo.CaptureNone {
		return nil, false
	}
	unsaved := true
	if pageJSON(page, unsavedScript, &unsaved) != nil || unsaved {
		return nil, false
	}
	state, err := page.SessionState()
	if err != nil {
		state = nil // the address alone
	}
	return state, true
}

func (s *Shell) sleepPages(now time.Time) {
	s.mu.Lock()
	idle := s.idlePages(now)
	s.mu.Unlock()
	for _, p := range idle {
		var state []byte
		if p.tab.view != nil {
			var ok bool
			if state, ok = quietPage(p.tab.view.Page()); !ok {
				continue
			}
		}
		s.mu.Lock()
		gone := s.sleepPage(p, state)
		s.mu.Unlock()
		if gone {
			p.tab.destroy()
		}
	}
}

// sleepPage takes p's page out of its tab, unless it was looked at while it
// was read. Called under s.mu.
func (s *Shell) sleepPage(p idlePage, state []byte) bool {
	v, known := s.webOwner(p.ws)
	if !known || s.webTabOf(p.ws, p.id) != p.tab || v != nil && s.webShowing(v, p.tab) || !s.maySleep(p.tab) {
		return false
	}
	if s.asleep == nil {
		s.asleep = map[string]*sleepingPage{}
	}
	t := p.tab
	s.asleep[webKey(p.ws, p.id)] = &sleepingPage{url: t.url, title: t.title, label: t.label, state: state, zoom: t.zoom, width: t.width, height: t.height}
	if p.id == "web" {
		delete(s.browsers, p.ws)
	} else {
		delete(s.extraWeb, webKey(p.ws, p.id))
	}
	t.resetTools()
	if v != nil {
		v.desk.forgetWeb(p.id) // its main tab makes the page again
	}
	return true
}
