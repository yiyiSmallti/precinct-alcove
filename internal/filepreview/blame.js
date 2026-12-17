  var blameBtn = document.getElementById('blameBtn');
  var blameStatus = document.getElementById('blameStatus');
  var blameCard = document.getElementById('blameCard');
  var blameData = null;
  blameBtn.hidden = true;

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
      '<div class="bc-meta"><span>' + esc(fmtDate(commit.authorTime)) + '</span><button class="bc-hash" title="点击复制完整哈希">' + esc(commit.shortOid || commit.oid.slice(0, 7)) + '</button></div>' +
      '<div class="bc-summary">' + esc(commit.summary || '(无提交说明)') + '</div>';
    var hashEl = blameCard.querySelector('.bc-hash');
    if (hashEl) {
      hashEl.onclick = function(ev) {
        ev.stopPropagation();
        function selectableHash() {
          hashEl.textContent = commit.oid;
          var range = document.createRange();
          range.selectNodeContents(hashEl);
          window.getSelection().removeAllRanges();
          window.getSelection().addRange(range);
          setStatus('已选中完整哈希，请按复制快捷键。');
        }
        if (!navigator.clipboard) return selectableHash();
        navigator.clipboard.writeText(commit.oid).then(function(){
          hashEl.textContent = '已复制';
          setTimeout(function(){ hashEl.textContent = commit.shortOid; }, 1000);
        }, selectableHash);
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
      else if (kind === 'stale') setStatus('文件内容已变化，请刷新预览后查看最新的行内 Blame。');
      else if (kind === 'too-large') setStatus('文件较大，暂不显示行内 Blame。');
      else setStatus('无法读取此文件的 Git 记录，请检查仓库或刷新预览。');
      return;
    }
    setStatus('');
    var rows = tbody.rows;
    var prevKey = '';
    for (var i = 0; i < rows.length; i++) {
      var cell = rows[i].insertCell(1);
      var info = (data.lines || [])[i];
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
  blameBtn.onclick = function(){
    var every = tbl.classList.toggle('every-line');
    blameBtn.classList.toggle('active', every);
    blameBtn.textContent = every ? '合并相同提交' : '逐行显示作者';
  };
  document.addEventListener('keydown', function(ev){ if (ev.key === 'Escape') hideCard(); });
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
    setStatus('正在加载行内 Blame…');
    fetch(blameURL).then(function(r){ return r.json(); }).then(function(data){
      blameData = data;
      applyBlame(data);
      blameBtn.hidden = data.kind !== 'ready';
    }).catch(function(){
      blameBtn.hidden = true;
      setStatus('读取 Git Blame 失败，请刷新预览。');
    });
  }
