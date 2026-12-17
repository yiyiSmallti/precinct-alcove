package filepreview

import "fmt"

// LineFragment is what to add to a URL for the page to open at a line,
// counted from 1; a line already shown scrolls into view when only the
// fragment changes.
func LineFragment(line int) string {
	if line <= 0 {
		return ""
	}
	return fmt.Sprintf("#L%d", line)
}

const gotoCSS = `
table.code tr.goto td { background: var(--accent-soft); }
mark.goto { background: var(--accent-soft); color: inherit; display: block; }
`

// gotoJS goes to the line the fragment names: a row of the code page, or a
// line of the source other pages can show.
const gotoJS = `
(function(){
  function go(){
    var m = /^#L(\d+)$/.exec(location.hash);
    if (!m) return;
    var n = +m[1];
    var body = document.getElementById('codeBody');
    if (body) {
      var old = body.querySelector('tr.goto');
      if (old) old.classList.remove('goto');
      var row = body.rows[n - 1];
      if (!row) return;
      row.classList.add('goto');
      row.scrollIntoView({block: 'center', inline: 'nearest'});
      return;
    }
    var raw = document.getElementById('rawView');
    var btn = document.getElementById('btnRaw') || document.getElementById('btnSrc');
    if (!raw || !btn) return;
    btn.click();
    // The JSON page lays its text out anew; lines are those of the file.
    var text = raw.source === undefined ? raw.textContent : raw.source;
    var at = 0;
    for (var i = 1; i < n; i++) {
      at = text.indexOf('\n', at) + 1;
      if (at === 0) return;
    }
    var end = text.indexOf('\n', at);
    if (end < 0) end = text.length;
    var mark = document.createElement('mark');
    mark.className = 'goto';
    mark.textContent = text.slice(at, end) || ' ';
    raw.textContent = '';
    raw.append(text.slice(0, at), mark, text.slice(end + 1));
    raw.source = text;
    mark.scrollIntoView({block: 'center', inline: 'nearest'});
  }
  go();
  window.addEventListener('hashchange', go);
})();`
