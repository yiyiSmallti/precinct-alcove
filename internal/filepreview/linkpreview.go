package filepreview

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// LinkPreview is what a web page says of itself.
type LinkPreview struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Host        string `json:"host"`
}

// LinkPreviews reads the previews of the pages that documents link to, while
// On says so.
type LinkPreviews struct {
	On   func() bool
	Read func(ctx context.Context, raw string) (LinkPreview, error)
}

// SetLinkPreviews has links in Markdown show a card when the pointer rests on
// them.
func (s *Server) SetLinkPreviews(l LinkPreviews) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.links = l
}

func (s *Server) linkPreviews() (LinkPreviews, bool) {
	s.mu.RLock()
	l := s.links
	s.mu.RUnlock()
	return l, l.On != nil && l.On()
}

func (s *Server) serveLink(w http.ResponseWriter, r *http.Request, filePath string) {
	l, on := s.linkPreviews()
	if !on || Inspect(filePath).Kind != KindMarkdown {
		http.NotFound(w, r)
		return
	}
	p, err := l.Read(r.Context(), r.URL.Query().Get("u"))
	if err != nil {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(p)
}

// withLinkCards adds the cards to a Markdown page, whose previews are at addr.
func withLinkCards(page, addr string) string {
	i := strings.LastIndex(page, "</body>")
	if i < 0 {
		return page
	}
	return page[:i] + linkCardHTML + "<script>(" + linkCardJS + ")(" + safeJSON(addr) + ");</script>\n" + page[i:]
}

const linkCardHTML = `<style>
#linkCard { position: fixed; z-index: 50; display: none; width: 320px; box-sizing: border-box; padding: 12px; pointer-events: none;
  background: var(--surface); color: var(--ink); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 8px 24px rgba(0,0,0,.16); font-size: 12px; line-height: 1.5; }
#linkCard b { display: block; font-size: 13px; overflow-wrap: anywhere; }
#linkCard p { margin: 4px 0; color: var(--ink2); overflow-wrap: anywhere; display: -webkit-box; -webkit-line-clamp: 4; -webkit-box-orient: vertical; overflow: hidden; }
#linkCard small { color: var(--ink3); font-size: 11.5px; }
</style><div id="linkCard" role="tooltip"><b></b><p></p><small></small></div>`

const linkCardJS = `function(addr){
  var card = document.getElementById('linkCard'), view = document.getElementById('mdView');
  if (!card || !view) return;
  var on = null, timer = 0, seen = {};
  function hide(){ on = null; clearTimeout(timer); card.style.display = 'none'; }
  function show(a, title, text, host){
    if (on !== a) return;
    var parts = card.children, values = [title, text, host];
    for (var i = 0; i < 3; i++) { parts[i].textContent = values[i] || ''; parts[i].style.display = values[i] ? '' : 'none'; }
    card.style.display = 'block';
    var r = a.getClientRects()[0] || a.getBoundingClientRect();
    var top = r.bottom + 8;
    if (top + card.offsetHeight > innerHeight - 8) top = Math.max(8, r.top - 8 - card.offsetHeight);
    card.style.top = top + 'px';
    card.style.left = Math.max(8, Math.min(r.left, innerWidth - card.offsetWidth - 8)) + 'px';
  }
  function rest(a){
    var url = a.href.split('#')[0], host = a.hostname;
    var done = function(p){ p ? show(a, p.title, p.description, p.host) : show(a, '', '没有读到这个网页的介绍', host); };
    if (url in seen) return done(seen[url]);
    show(a, '', '正在读取网页…', host);
    fetch(addr + '?u=' + encodeURIComponent(url)).then(function(r){
      if (r.status === 404) { if (on === a) hide(); return; }
      if (!r.ok) return done(null);
      return r.json().then(function(p){ seen[url] = p; done(p); });
    }).catch(function(){ done(null); });
  }
  view.addEventListener('mouseover', function(e){
    var a = e.target.closest && e.target.closest('a[href]');
    if (a === on) return;
    hide();
    if (!a || a.protocol !== 'https:') return;
    on = a;
    timer = setTimeout(function(){ rest(a); }, 500);
  });
  view.addEventListener('mouseleave', hide);
  addEventListener('scroll', hide, true);
  addEventListener('mousedown', hide, true);
}`
