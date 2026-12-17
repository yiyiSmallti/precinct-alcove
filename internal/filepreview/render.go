package filepreview

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"path/filepath"
	"strings"
)

func safeJSON(v any) string {
	b, _ := json.Marshal(v)
	// Prevent closing a <script> tag from inside embedded JSON.
	s := strings.ReplaceAll(string(b), "<", `\u003c`)
	s = strings.ReplaceAll(s, ">", `\u003e`)
	s = strings.ReplaceAll(s, "&", `\u0026`)
	return s
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func pageShell(title string, dark bool, extraCSS, body, script string) string {
	themeClass := "light"
	if dark {
		themeClass = "dark"
	}
	return `<!doctype html>
<html lang="zh-CN" class="` + themeClass + `">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + html.EscapeString(title) + `</title>
<style>
:root {
  --bg: #FCFDFD;
  --well: #F2F5F5;
  --surface: #FFFFFF;
  --line: #DFE4E5;
  --line-strong: #C8D0D2;
  --ink: #172027;
  --ink2: #4D5961;
  --ink3: #69747B;
  --accent: #1D5C99;
  --accent-soft: rgba(29, 92, 153, 0.10);
  --danger: #C2361F;
  --code-bg: #F4F6F7;
  --kw: #1D5C99;
  --str: #1E7A52;
  --num: #9A5B00;
  --cmt: #7D8991;
  --checker-a: #F2F5F5;
  --checker-b: #E6ECEC;
  --mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace;
  --sans: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
}
html.dark {
  --bg: #161B1F;
  --well: #1C2227;
  --surface: #1E252B;
  --line: #272F35;
  --line-strong: #38424A;
  --ink: #E3E9EC;
  --ink2: #A6B1B8;
  --ink3: #7D8991;
  --accent: #7AAEE4;
  --accent-soft: rgba(122, 174, 228, 0.14);
  --danger: #F27C63;
  --code-bg: #12171B;
  --kw: #7AAEE4;
  --str: #5CC08E;
  --num: #E4AF4C;
  --cmt: #7D8991;
  --checker-a: #1C2227;
  --checker-b: #242C33;
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  height: 100%;
  background: var(--bg);
  color: var(--ink);
  font-family: var(--sans);
  font-size: 13.5px;
  line-height: 1.6;
  -webkit-font-smoothing: antialiased;
}
.subbar {
  position: sticky;
  top: 0;
  z-index: 20;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 14px;
  background: var(--bg);
  border-bottom: 1px solid var(--line);
  font-size: 12px;
  color: var(--ink2);
  flex-wrap: wrap;
}
.subbar .spacer { flex: 1; }
.seg {
  display: inline-flex;
  background: var(--well);
  border: 1px solid var(--line);
  border-radius: 7px;
  padding: 2px;
  gap: 2px;
}
.seg button, .btn {
  appearance: none;
  border: 0;
  background: transparent;
  color: var(--ink2);
  font: inherit;
  font-size: 12px;
  padding: 3px 9px;
  border-radius: 5px;
  cursor: pointer;
}
.seg button.active {
  background: var(--surface);
  color: var(--ink);
  font-weight: 600;
  box-shadow: 0 1px 2px rgba(0,0,0,0.08);
}
.btn {
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink);
}
.btn:hover { border-color: var(--line-strong); background: var(--well); }
.search {
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink);
  border-radius: 6px;
  padding: 4px 8px;
  font: inherit;
  font-size: 12px;
  min-width: 150px;
  outline: none;
}
.search:focus { border-color: var(--accent); }
.banner {
  padding: 8px 14px;
  background: var(--accent-soft);
  color: var(--ink);
  border-bottom: 1px solid var(--line);
  font-size: 12px;
}
.meta-card {
  max-width: 440px;
  margin: 64px auto;
  padding: 24px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--well);
}
.meta-card h2 {
  margin: 0 0 8px 0;
  font-size: 16px;
  word-break: break-all;
}
.meta-card p { margin: 4px 0; color: var(--ink2); font-size: 13px; }
.meta-grid {
  margin-top: 14px;
  display: grid;
  grid-template-columns: 72px 1fr;
  gap: 6px 12px;
  font-size: 12.5px;
}
.meta-grid .k { color: var(--ink3); }
.meta-grid .v { color: var(--ink); word-break: break-all; font-family: var(--mono); font-size: 12px; }
` + extraCSS + `
</style>
</head>
<body>
` + body + `
<script>` + script + `</script>
</body>
</html>`
}

func renderImagePage(meta FileMeta, rawURL string, dark bool) string {
	css := `
body { display: flex; flex-direction: column; height: 100vh; overflow: hidden; }
.stage {
  flex: 1;
  overflow: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 20px;
  background-image:
    linear-gradient(45deg, var(--checker-b) 25%, transparent 25%),
    linear-gradient(-45deg, var(--checker-b) 25%, transparent 25%),
    linear-gradient(45deg, transparent 75%, var(--checker-b) 75%),
    linear-gradient(-45deg, transparent 75%, var(--checker-b) 75%);
  background-size: 16px 16px;
  background-position: 0 0, 0 8px, 8px -8px, -8px 0;
  background-color: var(--checker-a);
}
.stage img {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  box-shadow: 0 4px 20px rgba(0,0,0,0.12);
  border-radius: 4px;
  transition: transform 0.08s ease-out;
}
.stage.actual { align-items: flex-start; justify-content: flex-start; }
.stage.actual img { max-width: none; max-height: none; }
`
	body := `
<div class="subbar">
  <span id="dim">` + html.EscapeString(formatSize(meta.Size)) + `</span>
  <span class="spacer"></span>
  <button class="btn" id="zOut">－</button>
  <span id="zLbl" style="min-width:44px;text-align:center;">适应</span>
  <button class="btn" id="zIn">＋</button>
  <button class="btn" id="zFit">适应窗口</button>
  <button class="btn" id="zOne">100%</button>
</div>
<div class="stage" id="stage">
  <img id="img" src="` + html.EscapeString(rawURL) + `" alt="` + html.EscapeString(meta.Name) + `">
</div>`
	js := `
(function(){
  var img = document.getElementById('img');
  var stage = document.getElementById('stage');
  var dim = document.getElementById('dim');
  var zLbl = document.getElementById('zLbl');
  var baseSize = ` + safeJSON(formatSize(meta.Size)) + `;
  var scale = 0; // 0 = fit
  function apply() {
    if (scale === 0) {
      stage.classList.remove('actual');
      img.style.width = '';
      img.style.height = '';
      zLbl.textContent = '适应';
    } else {
      stage.classList.add('actual');
      if (img.naturalWidth) {
        img.style.width = Math.round(img.naturalWidth * scale) + 'px';
        img.style.height = 'auto';
      }
      zLbl.textContent = Math.round(scale * 100) + '%';
    }
  }
  img.addEventListener('load', function(){
    if (img.naturalWidth && img.naturalHeight) {
      dim.textContent = img.naturalWidth + ' × ' + img.naturalHeight + ' · ' + baseSize;
    }
  });
  document.getElementById('zFit').onclick = function(){ scale = 0; apply(); };
  document.getElementById('zOne').onclick = function(){ scale = 1; apply(); };
  document.getElementById('zIn').onclick = function(){ scale = scale === 0 ? 1.25 : Math.min(8, scale * 1.25); apply(); };
  document.getElementById('zOut').onclick = function(){ scale = scale === 0 ? 0.75 : Math.max(0.1, scale / 1.25); apply(); };
  stage.addEventListener('wheel', function(e){
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    var factor = e.deltaY < 0 ? 1.15 : 1 / 1.15;
    scale = scale === 0 ? factor : Math.min(8, Math.max(0.1, scale * factor));
    apply();
  }, {passive: false});
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderVideoPage(meta FileMeta, rawURL string, dark bool) string {
	css := `
body { display: flex; flex-direction: column; height: 100vh; }
.stage { flex: 1; display: flex; align-items: center; justify-content: center; padding: 20px; background: #0B0E11; }
video { max-width: 100%; max-height: 100%; border-radius: 8px; outline: none; }
`
	body := `
<div class="subbar">
  <span>` + html.EscapeString(meta.Name) + `</span>
  <span class="spacer"></span>
  <span>` + html.EscapeString(formatSize(meta.Size)) + `</span>
</div>
<div class="stage">
  <video controls preload="metadata" src="` + html.EscapeString(rawURL) + `"></video>
</div>`
	return pageShell(meta.Name, dark, css, body, "")
}

func renderAudioPage(meta FileMeta, rawURL string, dark bool) string {
	css := `
.audio-wrap { max-width: 480px; margin: 72px auto; padding: 28px; border-radius: 14px; border: 1px solid var(--line); background: var(--well); text-align: center; }
.audio-title { font-size: 16px; font-weight: 600; margin-bottom: 6px; word-break: break-all; }
.audio-sub { font-size: 12px; color: var(--ink3); margin-bottom: 20px; }
audio { width: 100%; }
`
	body := `
<div class="audio-wrap">
  <div class="audio-title">` + html.EscapeString(meta.Name) + `</div>
  <div class="audio-sub">` + html.EscapeString(meta.KindLabel+" · "+formatSize(meta.Size)) + `</div>
  <audio controls preload="metadata" src="` + html.EscapeString(rawURL) + `"></audio>
</div>`
	return pageShell(meta.Name, dark, css, body, "")
}

func renderCodePage(meta FileMeta, content string, truncated bool, dark bool) string {
	return renderCodePageWithBlame(meta, content, truncated, dark, "", false)
}

func renderCodePageWithBlame(meta FileMeta, content string, truncated bool, dark bool, blameURL string, blameOn bool) string {
	css := `
.code-wrap { padding: 12px 0 36px; overflow: auto; }
table.code { border-collapse: collapse; width: 100%; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; }
table.code td.ln {
  user-select: none;
  text-align: right;
  padding: 0 12px 0 14px;
  color: var(--ink3);
  vertical-align: top;
  width: 1%;
  white-space: nowrap;
  border-right: 1px solid var(--line);
}
table.code td.blame {
  display: none;
  user-select: none;
  padding: 0 10px;
  color: var(--ink3);
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 11.5px;
  vertical-align: top;
  width: 1%;
  max-width: 240px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  border-right: 1px solid var(--line);
  background: var(--well);
  cursor: pointer;
}
table.code.show-blame td.blame { display: table-cell; }
table.code td.blame.same-group { color: transparent; }
table.code td.blame.same-group:hover { color: var(--ink3); }
table.code td.blame.uncommitted { color: var(--accent); font-style: italic; }
table.code tr:hover td.blame { background: var(--code-bg); color: var(--ink2); }
table.code td.src { padding: 0 16px 0 14px; white-space: pre; tab-size: 4; }
table.code.wrap td.src { white-space: pre-wrap; word-break: break-word; }
.tok-kw { color: var(--kw); font-weight: 600; }
.tok-str { color: var(--str); }
.tok-num { color: var(--num); }
.tok-cmt { color: var(--cmt); font-style: italic; }
.btn.active { border-color: var(--accent); color: var(--accent); background: var(--well); font-weight: 600; }
.blame-status {
  display: none;
  padding: 6px 14px;
  font-size: 12px;
  color: var(--ink2);
  background: var(--well);
  border-bottom: 1px solid var(--line);
}
.blame-status.visible { display: block; }
#blameCard {
  display: none;
  position: fixed;
  z-index: 40;
  max-width: 360px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--line-strong);
  background: var(--paper);
  color: var(--ink);
  box-shadow: 0 8px 24px rgba(0,0,0,0.16);
  font-size: 12px;
  line-height: 1.5;
}
#blameCard .bc-head { font-weight: 600; margin-bottom: 2px; word-break: break-all; }
#blameCard .bc-meta { color: var(--ink3); font-size: 11.5px; margin-bottom: 6px; display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
#blameCard .bc-hash { font-family: var(--mono); padding: 1px 5px; border-radius: 4px; background: var(--well); border: 1px solid var(--line); cursor: pointer; color: var(--ink); }
#blameCard .bc-summary { white-space: pre-wrap; word-break: break-word; }
`
	banner := ""
	if truncated {
		banner = `<div class="banner">文件较大（` + html.EscapeString(formatSize(meta.Size)) + `），仅预览前 2 MB 内容。</div>`
	}
	blameBtnHTML := ""
	if blameURL != "" {
		activeCls := ""
		btnLabel := "行内 Blame"
		if blameOn {
			activeCls = " active"
			btnLabel = "隐藏 Blame"
		}
		blameBtnHTML = `<button class="btn` + activeCls + `" id="blameBtn">` + btnLabel + `</button>`
	}
	lines := strings.Count(content, "\n") + 1
	body := `
<div class="subbar">
  <span>` + html.EscapeString(meta.KindLabel) + ` · ` + fmt.Sprintf("%d 行", lines) + ` · ` + html.EscapeString(formatSize(meta.Size)) + `</span>
  <span class="spacer"></span>
  ` + blameBtnHTML + `
  <button class="btn" id="wrapBtn">自动换行</button>
  <button class="btn" id="copyBtn">复制全部</button>
</div>` + banner + `<div class="blame-status" id="blameStatus"></div>
<div class="code-wrap"><table class="code" id="codeTbl"><tbody id="codeBody"></tbody></table></div>
<div id="blameCard" role="dialog" aria-label="Blame 详情"></div>`
	js := `
(function(){
  var text = ` + safeJSON(content) + `;
  var ext = ` + safeJSON(meta.Ext) + `;
  var blameURL = ` + safeJSON(blameURL) + `;
  var blameOn = ` + fmt.Sprintf("%t", blameOn) + `;
  var tbody = document.getElementById('codeBody');
  var tbl = document.getElementById('codeTbl');
  var blameBtn = document.getElementById('blameBtn');
  var blameStatus = document.getElementById('blameStatus');
  var blameCard = document.getElementById('blameCard');
  var blameData = null;
  var blameLoading = false;
  var kwSet = new Set(['func','package','import','return','type','struct','interface','map','chan','go','defer','select','case','default','switch','for','range','if','else','var','const','break','continue','fallthrough','goto','function','let','class','extends','new','this','super','async','await','try','catch','finally','throw','export','from','as','def','lambda','with','yield','pass','raise','elif','in','not','and','or','None','True','False','true','false','null','nil','undefined','pub','fn','impl','trait','match','enum','mut','use','mod','crate','where','public','private','protected','static','void','int','string','bool','float','double','char','byte','final','abstract','SELECT','FROM','WHERE','INSERT','INTO','UPDATE','DELETE','JOIN','LEFT','RIGHT','INNER','ON','GROUP','BY','ORDER','LIMIT','CREATE','TABLE','ALTER','DROP','AS','AND','OR','NOT','NULL']);
  function esc(s){ return s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  function highlightLine(line) {
    if (ext === '.txt' || ext === '.log') return esc(line);
    var out = '';
    var i = 0, n = line.length;
    while (i < n) {
      var ch = line[i];
      if ((ch === '/' && line[i+1] === '/') || (ch === '#' && (ext === '.py' || ext === '.sh' || ext === '.zsh' || ext === '.bash' || ext === '.yaml' || ext === '.yml' || ext === '.toml' || ext === '.rb' || ext === '.env' || ext === '.ini' || ext === '.conf' || ext === ''))) {
        out += '<span class="tok-cmt">' + esc(line.slice(i)) + '</span>';
        break;
      }
      if (ch === '"' || ch === "'" || ch === '` + "`" + `') {
        var q = ch, j = i + 1;
        while (j < n && line[j] !== q) {
          if (line[j] === '\\') j++;
          j++;
        }
        if (j < n) j++;
        out += '<span class="tok-str">' + esc(line.slice(i, j)) + '</span>';
        i = j;
        continue;
      }
      if (/[0-9]/.test(ch) && (i === 0 || !/[A-Za-z0-9_]/.test(line[i-1]))) {
        var j = i;
        while (j < n && /[0-9a-fA-FxX._]/.test(line[j])) j++;
        out += '<span class="tok-num">' + esc(line.slice(i, j)) + '</span>';
        i = j;
        continue;
      }
      if (/[A-Za-z_]/.test(ch)) {
        var j = i;
        while (j < n && /[A-Za-z0-9_]/.test(line[j])) j++;
        var w = line.slice(i, j);
        if (kwSet.has(w)) {
          out += '<span class="tok-kw">' + esc(w) + '</span>';
        } else {
          out += esc(w);
        }
        i = j;
        continue;
      }
      out += esc(ch);
      i++;
    }
    return out;
  }
  function relTime(unixSec) {
    if (!unixSec) return '';
    var diff = Math.max(0, Math.floor(Date.now() / 1000) - unixSec);
    if (diff < 60) return '刚刚';
    if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
    if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前';
    if (diff < 2592000) return Math.floor(diff / 86400) + ' 天前';
    if (diff < 31536000) return Math.floor(diff / 2592000) + ' 个月前';
    return Math.floor(diff / 31536000) + ' 年前';
  }
  function fmtDate(unixSec) {
    if (!unixSec) return '';
    try { return new Date(unixSec * 1000).toLocaleString(); } catch(e) { return ''; }
  }
  var lines = text.replace(/\r\n/g, '\n').split('\n');
  var frag = [];
  for (var i = 0; i < lines.length; i++) {
    frag.push('<tr><td class="ln">' + (i + 1) + '</td><td class="blame" data-line="' + (i + 1) + '"></td><td class="src">' + highlightLine(lines[i]) + '</td></tr>');
  }
  tbody.innerHTML = frag.join('');

  function setStatus(msg) {
    if (!blameStatus) return;
    blameStatus.textContent = msg || '';
    blameStatus.classList.toggle('visible', !!msg);
  }
  function hideCard() {
    if (blameCard) blameCard.style.display = 'none';
  }
  function showCard(commit, x, y) {
    if (!blameCard || !commit) return;
    var heading = commit.authorEmail ? (commit.author + ' <' + commit.authorEmail + '>') : commit.author;
    blameCard.innerHTML =
      '<div class="bc-head">' + esc(heading) + '</div>' +
      '<div class="bc-meta"><span>' + esc(fmtDate(commit.authorTime)) + '</span><span class="bc-hash" title="点击复制完整哈希">' + esc(commit.shortOid || commit.oid.slice(0, 7)) + '</span></div>' +
      '<div class="bc-summary">' + esc(commit.summary || '(无提交说明)') + '</div>';
    var hashEl = blameCard.querySelector('.bc-hash');
    if (hashEl) {
      hashEl.onclick = function(ev) {
        ev.stopPropagation();
        if (navigator.clipboard) {
          navigator.clipboard.writeText(commit.oid).then(function(){
            hashEl.textContent = '已复制';
            setTimeout(function(){ hashEl.textContent = commit.shortOid || commit.oid.slice(0, 7); }, 1000);
          });
        }
      };
    }
    blameCard.style.display = 'block';
    var left = Math.min(window.innerWidth - blameCard.offsetWidth - 12, Math.max(12, x + 12));
    var top = Math.min(window.innerHeight - blameCard.offsetHeight - 12, Math.max(12, y + 12));
    blameCard.style.left = left + 'px';
    blameCard.style.top = top + 'px';
  }
  function applyBlame(data) {
    if (!data || data.kind !== 'ready') {
      tbl.classList.remove('show-blame');
      var kind = data ? data.kind : 'unavailable';
      if (kind === 'untracked') setStatus('该文件尚未提交到 Git，暂无行内 Blame 信息。');
      else if (kind === 'too-large') setStatus('文件较大，暂不显示行内 Blame。');
      else setStatus('当前文件不在 Git 仓库中，暂无行内 Blame 信息。');
      return;
    }
    setStatus('');
    var byLine = Object.create(null);
    (data.lines || []).forEach(function(item){ byLine[item.line] = item; });
    var cells = tbody.querySelectorAll('td.blame');
    var prevKey = '';
    for (var i = 0; i < cells.length; i++) {
      var cell = cells[i];
      var ln = Number(cell.getAttribute('data-line'));
      var info = byLine[ln];
      cell.className = 'blame';
      cell.removeAttribute('data-commit');
      if (!info) {
        cell.textContent = '';
        prevKey = '';
        continue;
      }
      if (info.uncommitted) {
        var key = 'uncommitted';
        cell.textContent = '未提交的改动';
        cell.classList.add('uncommitted');
        if (key === prevKey) cell.classList.add('same-group');
        prevKey = key;
        continue;
      }
      var c = (data.commits || [])[info.commitIndex];
      if (!c) {
        cell.textContent = '';
        prevKey = '';
        continue;
      }
      cell.setAttribute('data-commit', String(info.commitIndex));
      cell.textContent = c.author + ' · ' + relTime(c.authorTime);
      cell.title = c.author + ' (' + (c.shortOid || c.oid.slice(0, 7)) + ') · ' + (c.summary || '');
      if (c.oid === prevKey) cell.classList.add('same-group');
      prevKey = c.oid;
    }
    tbl.classList.add('show-blame');
  }
  function loadAndShowBlame() {
    if (!blameURL) return;
    if (blameData) {
      applyBlame(blameData);
      return;
    }
    if (blameLoading) return;
    blameLoading = true;
    setStatus('正在加载行内 Blame…');
    fetch(blameURL).then(function(r){ return r.json(); }).then(function(data){
      blameLoading = false;
      blameData = data;
      if (blameOn) applyBlame(data);
    }).catch(function(){
      blameLoading = false;
      if (blameOn) setStatus('读取 Git Blame 失败。');
    });
  }
  function syncBlameUI() {
    if (blameBtn) {
      blameBtn.classList.toggle('active', blameOn);
      blameBtn.textContent = blameOn ? '隐藏 Blame' : '行内 Blame';
    }
    if (blameOn) {
      loadAndShowBlame();
    } else {
      tbl.classList.remove('show-blame');
      setStatus('');
      hideCard();
    }
  }
  if (blameBtn) {
    blameBtn.onclick = function() {
      blameOn = !blameOn;
      syncBlameUI();
    };
  }
  tbody.addEventListener('click', function(ev) {
    var cell = ev.target && ev.target.closest ? ev.target.closest('td.blame') : null;
    if (!cell || !blameData || blameData.kind !== 'ready') {
      hideCard();
      return;
    }
    var idx = cell.getAttribute('data-commit');
    if (idx === null) {
      hideCard();
      return;
    }
    var c = (blameData.commits || [])[Number(idx)];
    if (c) showCard(c, ev.clientX, ev.clientY);
  });
  document.addEventListener('click', function(ev) {
    if (blameCard && blameCard.style.display === 'block' && !blameCard.contains(ev.target) && (!ev.target.closest || !ev.target.closest('td.blame'))) {
      hideCard();
    }
  });
  if (blameOn) {
    syncBlameUI();
  }
  document.getElementById('wrapBtn').onclick = function(){
    tbl.classList.toggle('wrap');
    this.textContent = tbl.classList.contains('wrap') ? '取消换行' : '自动换行';
  };
  document.getElementById('copyBtn').onclick = function(){
    var btn = this;
    if (navigator.clipboard) {
      navigator.clipboard.writeText(text).then(function(){
        btn.textContent = '已复制';
        setTimeout(function(){ btn.textContent = '复制全部'; }, 1200);
      });
    }
  };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderMarkdownPage(meta FileMeta, content string, assetPrefix string, truncated bool, dark bool) string {
	css := `
.md { max-width: 780px; margin: 0 auto; padding: 24px 28px 56px; font-size: 14px; line-height: 1.72; }
.md h1,.md h2,.md h3,.md h4 { margin: 1.4em 0 0.55em; line-height: 1.3; font-weight: 650; }
.md h1 { font-size: 1.75em; padding-bottom: 0.3em; border-bottom: 1px solid var(--line); }
.md h2 { font-size: 1.38em; padding-bottom: 0.25em; border-bottom: 1px solid var(--line); }
.md h3 { font-size: 1.15em; }
.md p { margin: 0.7em 0; }
.md a { color: var(--accent); text-decoration: none; }
.md a:hover { text-decoration: underline; }
.md code { font-family: var(--mono); font-size: 0.88em; background: var(--code-bg); padding: 2px 5px; border-radius: 4px; }
.md pre { background: var(--code-bg); border: 1px solid var(--line); border-radius: 8px; padding: 12px 14px; overflow: auto; }
.md pre code { background: transparent; padding: 0; font-size: 12.5px; line-height: 1.55; }
.md blockquote { margin: 0.9em 0; padding: 4px 14px; border-left: 3px solid var(--accent); color: var(--ink2); background: var(--well); border-radius: 0 6px 6px 0; }
.md ul,.md ol { padding-left: 1.6em; margin: 0.6em 0; }
.md li { margin: 0.25em 0; }
.md hr { border: 0; border-top: 1px solid var(--line); margin: 1.6em 0; }
.md img { max-width: 100%; border-radius: 6px; border: 1px solid var(--line); }
.md table { border-collapse: collapse; width: 100%; margin: 1em 0; font-size: 13px; }
.md th,.md td { border: 1px solid var(--line); padding: 6px 10px; text-align: left; }
.md th { background: var(--well); font-weight: 600; }
pre.raw-view { margin: 0; padding: 16px 20px 48px; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre-wrap; word-break: break-word; display: none; }
`
	banner := ""
	if truncated {
		banner = `<div class="banner">文件较大（` + html.EscapeString(formatSize(meta.Size)) + `），仅预览前 2 MB 内容。</div>`
	}
	body := `
<div class="subbar">
  <div class="seg">
    <button id="btnRender" class="active">渲染</button>
    <button id="btnRaw">源码</button>
  </div>
  <span class="spacer"></span>
  <span>` + html.EscapeString(formatSize(meta.Size)) + `</span>
</div>` + banner + `
<article class="md" id="mdView"></article>
<pre class="raw-view" id="rawView"></pre>`
	js := `
(function(){
  var src = ` + safeJSON(content) + `;
  var assetPrefix = ` + safeJSON(assetPrefix) + `;
  function esc(s){ return s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;'); }
  function resolveAsset(u) {
    u = u.trim();
    if (/^(https?:|data:|mailto:|#)/i.test(u)) return u;
    return assetPrefix + u.replace(/^\.\//, '');
  }
  function inline(s) {
    var codes = [];
    s = s.replace(/` + "`" + `([^` + "`" + `]+)` + "`" + `/g, function(_, c){
      codes.push('<code>' + esc(c) + '</code>');
      return '\x00CODE' + (codes.length - 1) + '\x00';
    });
    s = esc(s);
    s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)(?:\s+&quot;[^&]*&quot;)?\)/g, function(_, alt, u){
      return '<img src="' + esc(resolveAsset(u)) + '" alt="' + alt + '">';
    });
    s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, function(_, txt, u){
      var safe = /^(https?:|mailto:|#)/i.test(u) ? u : '#';
      return '<a href="' + esc(safe) + '" target="_blank" rel="noopener">' + txt + '</a>';
    });
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/__([^_]+)__/g, '<strong>$1</strong>');
    s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>');
    s = s.replace(/\*([^*\n]+)\*/g, '<em>$1</em>');
    s = s.replace(/\x00CODE(\d+)\x00/g, function(_, idx){ return codes[Number(idx)]; });
    return s;
  }
  function renderMD(text) {
    var lines = text.replace(/\r\n/g, '\n').split('\n');
    var out = [], i = 0, n = lines.length;
    while (i < n) {
      var line = lines[i];
      if (/^\s*$/.test(line)) { i++; continue; }
      var fence = line.match(/^(\x60{3,}|~{3,})(.*)$/);
      if (fence) {
        var mark = fence[1][0], mlen = fence[1].length;
        var buf = [];
        i++;
        while (i < n && !(lines[i].startsWith(mark.repeat(mlen)))) { buf.push(lines[i]); i++; }
        if (i < n) i++;
        out.push('<pre><code>' + esc(buf.join('\n')) + '</code></pre>');
        continue;
      }
      var h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) {
        var lv = h[1].length;
        out.push('<h' + lv + '>' + inline(h[2].replace(/\s+#+\s*$/, '')) + '</h' + lv + '>');
        i++; continue;
      }
      if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { out.push('<hr>'); i++; continue; }
      if (/^>\s?/.test(line)) {
        var q = [];
        while (i < n && /^>\s?/.test(lines[i])) { q.push(lines[i].replace(/^>\s?/, '')); i++; }
        out.push('<blockquote>' + renderMD(q.join('\n')) + '</blockquote>');
        continue;
      }
      if (line.indexOf('|') >= 0 && i + 1 < n && /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/.test(lines[i+1])) {
        var splitRow = function(r){ return r.trim().replace(/^\||\|$/g,'').split('|').map(function(c){ return c.trim(); }); };
        var head = splitRow(line);
        i += 2;
        var rows = [];
        while (i < n && lines[i].indexOf('|') >= 0 && !/^\s*$/.test(lines[i])) { rows.push(splitRow(lines[i])); i++; }
        var th = '<thead><tr>' + head.map(function(c){ return '<th>' + inline(c) + '</th>'; }).join('') + '</tr></thead>';
        var tb = '<tbody>' + rows.map(function(r){ return '<tr>' + r.map(function(c){ return '<td>' + inline(c) + '</td>'; }).join('') + '</tr>'; }).join('') + '</tbody>';
        out.push('<table>' + th + tb + '</table>');
        continue;
      }
      if (/^\s*[-*+]\s+/.test(line)) {
        var items = [];
        while (i < n && /^\s*[-*+]\s+/.test(lines[i])) {
          var it = lines[i].replace(/^\s*[-*+]\s+/, '');
          it = it.replace(/^\[([ xX])\]\s+/, function(_, ck){ return '<input type="checkbox" disabled' + (ck !== ' ' ? ' checked' : '') + '> '; });
          items.push('<li>' + inline(it) + '</li>');
          i++;
        }
        out.push('<ul>' + items.join('') + '</ul>');
        continue;
      }
      if (/^\s*\d+\.\s+/.test(line)) {
        var items = [];
        while (i < n && /^\s*\d+\.\s+/.test(lines[i])) {
          items.push('<li>' + inline(lines[i].replace(/^\s*\d+\.\s+/, '')) + '</li>');
          i++;
        }
        out.push('<ol>' + items.join('') + '</ol>');
        continue;
      }
      var para = [];
      while (i < n && !/^\s*$/.test(lines[i]) && !/^(#{1,6}\s|>|(\x60{3,}|~{3,})|\s*[-*+]\s+|\s*\d+\.\s+)/.test(lines[i])) {
        para.push(lines[i]);
        i++;
      }
      out.push('<p>' + inline(para.join('\n')).replace(/\n/g, '<br>') + '</p>');
    }
    return out.join('\n');
  }
  var mdEl = document.getElementById('mdView');
  var rawEl = document.getElementById('rawView');
  mdEl.innerHTML = renderMD(src);
  rawEl.textContent = src;
  var bR = document.getElementById('btnRender'), bRaw = document.getElementById('btnRaw');
  bR.onclick = function(){ bR.classList.add('active'); bRaw.classList.remove('active'); mdEl.style.display=''; rawEl.style.display='none'; };
  bRaw.onclick = function(){ bRaw.classList.add('active'); bR.classList.remove('active'); mdEl.style.display='none'; rawEl.style.display='block'; };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderHTMLPage(meta FileMeta, content string, rawURL string, truncated bool, dark bool) string {
	css := `
body { display: flex; flex-direction: column; height: 100vh; }
iframe#frame { flex: 1; width: 100%; border: 0; background: #fff; }
pre#rawView { flex: 1; margin: 0; padding: 16px 20px; overflow: auto; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre-wrap; word-break: break-word; display: none; }
`
	body := `
<div class="subbar">
  <div class="seg">
    <button id="btnPage" class="active">页面</button>
    <button id="btnSrc">源码</button>
  </div>
  <span class="spacer"></span>
  <span>` + html.EscapeString(formatSize(meta.Size)) + `</span>
</div>
<iframe id="frame" sandbox="allow-scripts allow-forms" src="` + html.EscapeString(rawURL) + `"></iframe>
<pre id="rawView"></pre>`
	js := `
(function(){
  var src = ` + safeJSON(content) + `;
  var f = document.getElementById('frame'), r = document.getElementById('rawView');
  r.textContent = src;
  var bP = document.getElementById('btnPage'), bS = document.getElementById('btnSrc');
  bP.onclick = function(){ bP.classList.add('active'); bS.classList.remove('active'); f.style.display=''; r.style.display='none'; };
  bS.onclick = function(){ bS.classList.add('active'); bP.classList.remove('active'); f.style.display='none'; r.style.display='block'; };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderJSONPage(meta FileMeta, content string, truncated bool, dark bool) string {
	css := `
.tree { padding: 14px 18px 48px; font-family: var(--mono); font-size: 12.5px; line-height: 1.6; }
details { margin-left: 16px; }
details > summary { cursor: pointer; list-style: none; }
details > summary::-webkit-details-marker { display: none; }
details > summary::before { content: "▸ "; color: var(--ink3); display: inline-block; width: 14px; }
details[open] > summary::before { content: "▾ "; }
.row { margin-left: 16px; }
.jk { color: var(--kw); }
.js { color: var(--str); }
.jn { color: var(--num); }
.jb { color: var(--accent); font-weight: 600; }
.jnull { color: var(--ink3); font-style: italic; }
.jmeta { color: var(--ink3); font-size: 11.5px; }
.err { padding: 10px 14px; color: var(--danger); font-size: 12.5px; border-bottom: 1px solid var(--line); }
pre.raw-view { margin: 0; padding: 16px 20px 48px; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre-wrap; word-break: break-word; display: none; }
`
	banner := ""
	if truncated {
		banner = `<div class="banner">文件较大（` + html.EscapeString(formatSize(meta.Size)) + `），仅预览前 2 MB 内容。</div>`
	}
	body := `
<div class="subbar">
  <div class="seg">
    <button id="btnTree" class="active">树形</button>
    <button id="btnRaw">源码</button>
  </div>
  <button class="btn" id="expandAll">全部展开</button>
  <button class="btn" id="collapseAll">全部折叠</button>
  <span class="spacer"></span>
  <span>` + html.EscapeString(formatSize(meta.Size)) + `</span>
</div>` + banner + `
<div id="errBox" class="err" style="display:none;"></div>
<div id="treeView" class="tree"></div>
<pre id="rawView" class="raw-view"></pre>`
	js := `
(function(){
  var raw = ` + safeJSON(content) + `;
  var isLines = ` + safeJSON(meta.Ext == ".jsonl" || meta.Ext == ".ndjson") + `;
  var treeEl = document.getElementById('treeView');
  var rawEl = document.getElementById('rawView');
  var errEl = document.getElementById('errBox');
  function esc(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  function build(val, key, depth) {
    var prefix = key !== null ? '<span class="jk">' + esc(JSON.stringify(key)) + '</span>: ' : '';
    if (val === null) return '<div class="row">' + prefix + '<span class="jnull">null</span></div>';
    if (typeof val === 'boolean') return '<div class="row">' + prefix + '<span class="jb">' + val + '</span></div>';
    if (typeof val === 'number') return '<div class="row">' + prefix + '<span class="jn">' + val + '</span></div>';
    if (typeof val === 'string') return '<div class="row">' + prefix + '<span class="js">' + esc(JSON.stringify(val)) + '</span></div>';
    var isArr = Array.isArray(val);
    var keys = isArr ? val : Object.keys(val);
    var len = keys.length;
    if (len === 0) return '<div class="row">' + prefix + (isArr ? '[]' : '{}') + '</div>';
    var open = depth < 2 ? ' open' : '';
    var meta = isArr ? '[' + len + ' 项]' : '{' + len + ' 键}';
    var inner = '';
    if (isArr) {
      for (var i = 0; i < len; i++) inner += build(val[i], i, depth + 1);
    } else {
      for (var i = 0; i < len; i++) inner += build(val[keys[i]], keys[i], depth + 1);
    }
    return '<details' + open + '><summary>' + prefix + '<span class="jmeta">' + meta + '</span></summary>' + inner + '</details>';
  }
  try {
    var parsed;
    if (isLines) {
      parsed = raw.split(/\r?\n/).filter(function(l){ return l.trim() !== ''; }).map(function(l){ return JSON.parse(l); });
      rawEl.textContent = raw;
    } else {
      parsed = JSON.parse(raw);
      rawEl.textContent = JSON.stringify(parsed, null, 2);
    }
    treeEl.innerHTML = build(parsed, null, 0);
  } catch (e) {
    errEl.style.display = 'block';
    errEl.textContent = 'JSON 解析失败：' + e.message + '（已显示原始内容）';
    rawEl.textContent = raw;
    treeEl.style.display = 'none';
    rawEl.style.display = 'block';
  }
  var bT = document.getElementById('btnTree'), bR = document.getElementById('btnRaw');
  bT.onclick = function(){ bT.classList.add('active'); bR.classList.remove('active'); treeEl.style.display=''; rawEl.style.display='none'; };
  bR.onclick = function(){ bR.classList.add('active'); bT.classList.remove('active'); treeEl.style.display='none'; rawEl.style.display='block'; };
  document.getElementById('expandAll').onclick = function(){ treeEl.querySelectorAll('details').forEach(function(d){ d.open = true; }); };
  document.getElementById('collapseAll').onclick = function(){ treeEl.querySelectorAll('details').forEach(function(d, idx){ d.open = idx === 0; }); };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderCSVPage(meta FileMeta, td *tableData, rawContent string, dark bool) string {
	css := `
.tbl-wrap { overflow: auto; height: calc(100vh - 45px); }
table.grid { border-collapse: collapse; width: 100%; font-size: 12.5px; }
table.grid th, table.grid td { border: 1px solid var(--line); padding: 6px 10px; text-align: left; max-width: 360px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
table.grid th { position: sticky; top: 0; background: var(--well); font-weight: 600; z-index: 2; }
table.grid td.rn, table.grid th.rn { color: var(--ink3); text-align: right; width: 1%; background: var(--well); font-family: var(--mono); font-size: 11.5px; }
table.grid tr:hover td { background: var(--accent-soft); }
pre.raw-view { margin: 0; padding: 16px 20px; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre; overflow: auto; display: none; }
`
	banner := ""
	if td.Truncated {
		banner = `<div class="banner">表格行数较多，已截断展示前 ` + fmt.Sprintf("%d", len(td.Rows)) + ` 行。</div>`
	}
	body := `
<div class="subbar">
  <div class="seg">
    <button id="btnTbl" class="active">表格</button>
    <button id="btnRaw">源码</button>
  </div>
  <input class="search" id="q" placeholder="筛选行…">
  <span class="spacer"></span>
  <span id="stat">` + fmt.Sprintf("%d 行 × %d 列", len(td.Rows), len(td.Headers)) + `</span>
</div>` + banner + `
<div class="tbl-wrap" id="tblWrap"><table class="grid"><thead id="th"></thead><tbody id="tb"></tbody></table></div>
<pre class="raw-view" id="rawView"></pre>`
	js := `
(function(){
  var headers = ` + safeJSON(td.Headers) + ` || [];
  var rows = ` + safeJSON(td.Rows) + ` || [];
  var raw = ` + safeJSON(rawContent) + `;
  var th = document.getElementById('th'), tb = document.getElementById('tb'), stat = document.getElementById('stat');
  function esc(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  th.innerHTML = '<tr><th class="rn">#</th>' + headers.map(function(h){ return '<th title="' + esc(h) + '">' + esc(h) + '</th>'; }).join('') + '</tr>';
  function draw(filter) {
    var f = (filter || '').toLowerCase();
    var out = [], shown = 0;
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i];
      if (f && !r.some(function(c){ return String(c).toLowerCase().indexOf(f) >= 0; })) continue;
      shown++;
      var cells = '<td class="rn">' + (i + 1) + '</td>';
      for (var j = 0; j < Math.max(headers.length, r.length); j++) {
        var v = r[j] || '';
        cells += '<td title="' + esc(v) + '">' + esc(v) + '</td>';
      }
      out.push('<tr>' + cells + '</tr>');
    }
    tb.innerHTML = out.join('');
    stat.textContent = shown + ' / ' + rows.length + ' 行 × ' + headers.length + ' 列';
  }
  draw('');
  document.getElementById('q').oninput = function(){ draw(this.value); };
  var rawEl = document.getElementById('rawView'), wrapEl = document.getElementById('tblWrap');
  rawEl.textContent = raw;
  var bT = document.getElementById('btnTbl'), bR = document.getElementById('btnRaw');
  bT.onclick = function(){ bT.classList.add('active'); bR.classList.remove('active'); wrapEl.style.display=''; rawEl.style.display='none'; };
  bR.onclick = function(){ bR.classList.add('active'); bT.classList.remove('active'); wrapEl.style.display='none'; rawEl.style.display='block'; };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderDocxPage(meta FileMeta, blocks []docxBlock, mediaPrefix string, dark bool) string {
	css := `
.doc { max-width: 760px; margin: 0 auto; padding: 28px 32px 64px; font-size: 14px; line-height: 1.75; }
.doc h1,.doc h2,.doc h3,.doc h4 { margin: 1.3em 0 0.5em; line-height: 1.35; }
.doc h1 { font-size: 1.65em; }
.doc h2 { font-size: 1.35em; }
.doc h3 { font-size: 1.15em; }
.doc p { margin: 0.65em 0; white-space: pre-wrap; }
.doc img { max-width: 100%; margin: 12px 0; border-radius: 6px; border: 1px solid var(--line); }
.doc table { border-collapse: collapse; width: 100%; margin: 14px 0; font-size: 13px; }
.doc td, .doc th { border: 1px solid var(--line); padding: 6px 10px; vertical-align: top; white-space: pre-wrap; }
.doc tr:first-child td { background: var(--well); font-weight: 600; }
`
	var sb strings.Builder
	sb.WriteString(`<div class="subbar"><span>Word 文档内置预览</span><span class="spacer"></span><span>`)
	sb.WriteString(html.EscapeString(formatSize(meta.Size)))
	sb.WriteString(`</span></div><article class="doc">`)
	if len(blocks) == 0 {
		sb.WriteString(`<p style="color:var(--ink3)">文档内容为空或未包含可提取文本。</p>`)
	}
	for _, b := range blocks {
		switch b.Kind {
		case "heading":
			lv := b.Level
			if lv < 1 || lv > 6 {
				lv = 2
			}
			sb.WriteString(fmt.Sprintf("<h%d>", lv))
			writeDocxRuns(&sb, b.Runs)
			sb.WriteString(fmt.Sprintf("</h%d>", lv))
		case "p":
			sb.WriteString("<p>")
			writeDocxRuns(&sb, b.Runs)
			sb.WriteString("</p>")
		case "image":
			src := mediaPrefix + url.PathEscape(b.Media)
			// Keep slash separators inside media path unescaped for clean routing.
			src = mediaPrefix + strings.ReplaceAll(url.PathEscape(b.Media), "%2F", "/")
			sb.WriteString(`<img src="` + html.EscapeString(src) + `" alt="">`)
		case "table":
			sb.WriteString("<table>")
			for _, row := range b.Rows {
				sb.WriteString("<tr>")
				for _, cell := range row {
					sb.WriteString("<td>" + html.EscapeString(cell) + "</td>")
				}
				sb.WriteString("</tr>")
			}
			sb.WriteString("</table>")
		}
	}
	sb.WriteString(`</article>`)
	return pageShell(meta.Name, dark, css, sb.String(), "")
}

func writeDocxRuns(sb *strings.Builder, runs []docxRun) {
	for _, r := range runs {
		t := html.EscapeString(r.Text)
		if r.Bold {
			t = "<strong>" + t + "</strong>"
		}
		if r.Italic {
			t = "<em>" + t + "</em>"
		}
		sb.WriteString(t)
	}
}

func renderXlsxPage(meta FileMeta, sheets []xlsxSheet, dark bool) string {
	css := `
.sheets { display: flex; gap: 4px; overflow-x: auto; max-width: 60%; }
.tbl-wrap { overflow: auto; height: calc(100vh - 45px); }
table.grid { border-collapse: collapse; width: 100%; font-size: 12.5px; }
table.grid th, table.grid td { border: 1px solid var(--line); padding: 6px 10px; text-align: left; max-width: 320px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
table.grid th { position: sticky; top: 0; background: var(--well); font-weight: 600; z-index: 2; }
table.grid td.rn, table.grid th.rn { color: var(--ink3); text-align: right; width: 1%; background: var(--well); font-family: var(--mono); font-size: 11.5px; }
`
	body := `
<div class="subbar">
  <div class="seg sheets" id="tabs"></div>
  <input class="search" id="q" placeholder="筛选行…">
  <span class="spacer"></span>
  <span id="stat"></span>
</div>
<div class="tbl-wrap"><table class="grid"><thead id="th"></thead><tbody id="tb"></tbody></table></div>`
	js := `
(function(){
  var sheets = ` + safeJSON(sheets) + ` || [];
  var tabs = document.getElementById('tabs'), th = document.getElementById('th'), tb = document.getElementById('tb'), stat = document.getElementById('stat'), q = document.getElementById('q');
  var cur = 0;
  function esc(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  function renderTabs() {
    tabs.innerHTML = '';
    sheets.forEach(function(sh, idx){
      var b = document.createElement('button');
      b.textContent = sh.name || ('Sheet ' + (idx + 1));
      if (idx === cur) b.className = 'active';
      b.onclick = function(){ cur = idx; renderTabs(); draw(); };
      tabs.appendChild(b);
    });
  }
  function draw() {
    if (!sheets.length) {
      th.innerHTML = '';
      tb.innerHTML = '<tr><td style="padding:20px;color:var(--ink3)">工作簿为空</td></tr>';
      stat.textContent = '0 工作表';
      return;
    }
    var sh = sheets[cur];
    var rows = sh.rows || [];
    var f = (q.value || '').toLowerCase();
    var maxCols = 0;
    rows.forEach(function(r){ if (r.length > maxCols) maxCols = r.length; });
    if (rows.length === 0) {
      th.innerHTML = '';
      tb.innerHTML = '<tr><td style="padding:20px;color:var(--ink3)">此工作表为空</td></tr>';
      stat.textContent = '0 行';
      return;
    }
    var header = rows[0];
    var hCells = '<th class="rn">#</th>';
    for (var c = 0; c < maxCols; c++) hCells += '<th>' + esc(header[c] || '') + '</th>';
    th.innerHTML = '<tr>' + hCells + '</tr>';
    var out = [], shown = 0;
    for (var i = 1; i < rows.length; i++) {
      var r = rows[i];
      if (f && !r.some(function(v){ return String(v).toLowerCase().indexOf(f) >= 0; })) continue;
      shown++;
      var cells = '<td class="rn">' + i + '</td>';
      for (var c = 0; c < maxCols; c++) {
        var v = r[c] || '';
        cells += '<td title="' + esc(v) + '">' + esc(v) + '</td>';
      }
      out.push('<tr>' + cells + '</tr>');
    }
    tb.innerHTML = out.join('');
    stat.textContent = shown + ' 行 × ' + maxCols + ' 列' + (sh.truncated ? '（已截断）' : '');
  }
  q.oninput = draw;
  renderTabs();
  draw();
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderPptxPage(meta FileMeta, slides []pptxSlide, dark bool) string {
	css := `
.deck { max-width: 760px; margin: 0 auto; padding: 20px 24px 56px; display: flex; flex-direction: column; gap: 16px; }
.slide { border: 1px solid var(--line); border-radius: 10px; background: var(--surface); padding: 20px 24px; box-shadow: 0 2px 8px rgba(0,0,0,0.04); }
.slide-num { font-size: 11.5px; color: var(--ink3); font-family: var(--mono); margin-bottom: 10px; }
.slide h3 { margin: 0 0 10px; font-size: 16px; }
.slide p { margin: 6px 0; font-size: 13.5px; color: var(--ink2); white-space: pre-wrap; }
`
	var sb strings.Builder
	sb.WriteString(`<div class="subbar"><span>PPT 幻灯片内置预览</span><span class="spacer"></span><span>`)
	sb.WriteString(fmt.Sprintf("%d 页 · %s", len(slides), html.EscapeString(formatSize(meta.Size))))
	sb.WriteString(`</span></div><div class="deck">`)
	if len(slides) == 0 {
		sb.WriteString(`<div class="slide"><p>未找到可提取的幻灯片文本。</p></div>`)
	}
	for _, sl := range slides {
		sb.WriteString(`<section class="slide"><div class="slide-num">第 ` + fmt.Sprintf("%d", sl.Number) + ` 页</div>`)
		for i, p := range sl.Paragraphs {
			if i == 0 {
				sb.WriteString("<h3>" + html.EscapeString(p) + "</h3>")
			} else {
				sb.WriteString("<p>" + html.EscapeString(p) + "</p>")
			}
		}
		sb.WriteString(`</section>`)
	}
	sb.WriteString(`</div>`)
	return pageShell(meta.Name, dark, css, sb.String(), "")
}

func renderZipPage(meta FileMeta, entries []zipEntryInfo, truncated bool, dark bool) string {
	css := `
.tbl-wrap { overflow: auto; height: calc(100vh - 45px); }
table.grid { border-collapse: collapse; width: 100%; font-size: 12.5px; }
table.grid th, table.grid td { border-bottom: 1px solid var(--line); padding: 7px 12px; text-align: left; }
table.grid th { position: sticky; top: 0; background: var(--well); font-weight: 600; }
table.grid td.num { text-align: right; font-family: var(--mono); color: var(--ink2); white-space: nowrap; }
table.grid td.name { font-family: var(--mono); word-break: break-all; }
`
	banner := ""
	if truncated {
		banner = `<div class="banner">压缩包条目较多，仅展示前 5000 项。</div>`
	}
	body := `
<div class="subbar">
  <input class="search" id="q" placeholder="搜索压缩包内文件…">
  <span class="spacer"></span>
  <span id="stat">` + fmt.Sprintf("%d 项 · %s", len(entries), html.EscapeString(formatSize(meta.Size))) + `</span>
</div>` + banner + `
<div class="tbl-wrap"><table class="grid"><thead><tr><th>路径</th><th style="text-align:right">大小</th><th style="text-align:right">修改时间</th></tr></thead><tbody id="tb"></tbody></table></div>`
	js := `
(function(){
  var items = ` + safeJSON(entries) + ` || [];
  var tb = document.getElementById('tb'), stat = document.getElementById('stat');
  function esc(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  function fmt(n){
    if (n >= 1048576) return (n/1048576).toFixed(2) + ' MB';
    if (n >= 1024) return (n/1024).toFixed(1) + ' KB';
    return n + ' B';
  }
  function draw(f) {
    var fl = (f || '').toLowerCase();
    var out = [], n = 0;
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      if (fl && it.name.toLowerCase().indexOf(fl) < 0) continue;
      n++;
      out.push('<tr><td class="name">' + esc(it.name) + '</td><td class="num">' + (it.dir ? '目录' : fmt(it.size)) + '</td><td class="num">' + esc(it.modTime) + '</td></tr>');
    }
    tb.innerHTML = out.join('');
    stat.textContent = n + ' / ' + items.length + ' 项';
  }
  draw('');
  document.getElementById('q').oninput = function(){ draw(this.value); };
})();`
	return pageShell(meta.Name, dark, css, body, js)
}

func renderFallbackPage(meta FileMeta, message string, dark bool) string {
	mod := "—"
	if !meta.ModTime.IsZero() {
		mod = meta.ModTime.Format("2006-01-02 15:04:05")
	}
	if message == "" {
		if meta.Err != "" {
			message = "无法读取该文件：" + meta.Err
		} else {
			message = "该文件格式暂不支持直接预览，可以点击右上角用系统默认程序打开。"
		}
	}
	body := `
<div class="meta-card">
  <h2>` + html.EscapeString(meta.Name) + `</h2>
  <p>` + html.EscapeString(message) + `</p>
  <div class="meta-grid">
    <div class="k">类型</div><div class="v">` + html.EscapeString(meta.KindLabel) + `</div>
    <div class="k">大小</div><div class="v">` + html.EscapeString(formatSize(meta.Size)) + `</div>
    <div class="k">修改时间</div><div class="v">` + html.EscapeString(mod) + `</div>
    <div class="k">路径</div><div class="v">` + html.EscapeString(filepath.Clean(meta.Path)) + `</div>
  </div>
</div>`
	return pageShell(meta.Name, dark, "", body, "")
}
