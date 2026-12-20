package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/image/draw"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// How long a page gets to react to an action, and to load when the action
// led to another page, before its result says where the page is.
const (
	browserSettle     = 150 * time.Millisecond
	browserSettleLoad = 10 * time.Second
)

// The time a click has to start a download, and the longest side of a
// whole-page picture, in CSS pixels: models refuse larger ones.
const (
	downloadStart = 10 * time.Second
	fullPageLimit = 8000
)

// browserEffects adds to an action's result what it did to the page's
// address and title, so that the agent need not ask.
func browserEffects(ctx context.Context, page *mygo.Page, before string, value any, title func() string) any {
	select {
	case <-ctx.Done():
		return value
	case <-time.After(browserSettle):
	}
	if page.IsLoading() {
		load, cancel := context.WithTimeout(ctx, browserSettleLoad)
		waitLoaded(load, page)
		cancel()
	}
	out, ok := value.(map[string]any)
	if !ok {
		out = map[string]any{"value": value}
	}
	if now := page.URL(); now != before {
		out["effects"] = map[string]any{"url": now, "title": title(), "loading": page.IsLoading()}
	} else if page.IsLoading() {
		out["effects"] = map[string]any{"loading": true}
	}
	return out
}

// errUnseenPage: a page no pane has shown yet has no size to draw at.
var errUnseenPage = errors.New("这个标签页还没有在窗口里显示过，暂时不能截图。请用 tab_switch 切到它；工作区不在屏幕上时请让用户打开，或改用 snapshot")

type pageMetrics struct {
	X, Y          float64
	Width, Height int
	Full          int
}

func evalInto(ctx context.Context, page browserctl.Page, code string, out any) error {
	v, err := page.EvalContext(ctx, code)
	if err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// captureFullPage scrolls the page through its viewport and joins the
// pictures. Fixed and sticky elements are on the first one alone. The
// scroll position and the elements are put back, also when it is canceled.
func captureFullPage(ctx context.Context, page browserctl.Page, capture func() ([]byte, error), format string) (any, error) {
	var m pageMetrics
	if err := evalInto(ctx, page, `({X:scrollX,Y:scrollY,Width:innerWidth,Height:innerHeight,Full:Math.max(document.documentElement.scrollHeight,innerHeight)})`, &m); err != nil {
		return nil, err
	}
	if m.Width <= 0 || m.Height <= 0 {
		return nil, errUnseenPage
	}
	defer func() {
		back, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = page.EvalContext(back, fmt.Sprintf(`(() => {
  const key = Symbol.for('alcove.browser.pinned')
  for (const [e, value, priority] of window[key] || []) e.style.setProperty('visibility', value, priority)
  delete window[key]
  scrollTo({left:%g,top:%g,behavior:'instant'})
})()`, m.X, m.Y))
	}()
	full := min(m.Full, fullPageLimit)
	dst := image.NewRGBA(image.Rect(0, 0, m.Width, full))
	for top := 0; top < full; top += m.Height {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var at float64
		if err := evalInto(ctx, page, fmt.Sprintf(`(async () => {
  const key = Symbol.for('alcove.browser.pinned')
  if (%t) window[key] ??= [...document.querySelectorAll('body *')].filter(e => ['fixed','sticky'].includes(getComputedStyle(e).position)).map(e => {
    const old = [e, e.style.getPropertyValue('visibility'), e.style.getPropertyPriority('visibility')]
    e.style.setProperty('visibility', 'hidden', 'important')
    return old
  })
  scrollTo({left:0,top:%d,behavior:'instant'})
  await new Promise(done => setTimeout(done, 120))
  return scrollY
})()`, top > 0, top), &at); err != nil {
			return nil, err
		}
		data, err := capture()
		if err != nil {
			return nil, err
		}
		src, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		y := int(at)
		draw.ApproxBiLinear.Scale(dst, image.Rect(0, y, m.Width, y+m.Height), src, src.Bounds(), draw.Src, nil)
		if y < top {
			break // the page ends here: it could not scroll as far as asked
		}
	}
	var buf bytes.Buffer
	mime := "image/png"
	var err error
	if format == "jpeg" {
		mime = "image/jpeg"
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&buf, dst)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"image": base64.StdEncoding.EncodeToString(buf.Bytes()), "mimeType": mime, "truncated": m.Full > full}, nil
}

// savePDF keeps the page as a PDF among the browser's temporary files, until
// Alcove quits.
func (s *Shell) savePDF(print func(mygo.PDFOptions) ([]byte, error)) (any, error) {
	data, err := print(mygo.PDFOptions{PageSize: mygo.PageA4, Background: true})
	if err != nil {
		return nil, err
	}
	dir, err := s.browserTemp("page-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "page.pdf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return map[string]string{"path": path}, nil
}

// downloadDest checks where a download goes: a new file under the working
// folder, also through links.
func downloadDest(dir, name string) (string, error) {
	path := filepath.FromSlash(name)
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return "", errors.New("只能保存到工作目录中")
		}
		path = rel
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || path == "." || strings.ContainsAny(path, "\r\n\x00") {
		return "", errors.New("只能保存到工作目录中")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	switch _, err := root.Lstat(path); {
	case err == nil:
		return "", errors.New("这个文件已存在，请换一个文件名")
	case !errors.Is(err, os.ErrNotExist):
		return "", errors.New("只能保存到工作目录中")
	}
	return path, nil
}

// keepDownload moves a finished download to its place under dir. It never
// replaces a file, nor leaves dir through a link made meanwhile.
func keepDownload(dir, path, from string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if parent := filepath.Dir(path); parent != "." {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if e := dst.Close(); err == nil {
		err = e
	}
	if err != nil {
		root.Remove(path)
	}
	return err
}

// downloadFrom clicks an element and keeps the download that starts. settle
// hears how it ended, and where the file downloaded to part was kept.
func (s *Shell) downloadFrom(ctx context.Context, tab *browserTab, c browserctl.Command, approved string, settle func(part, path string, err error)) (out any, err error) {
	path, err := downloadDest(c.Root, c.Path)
	if err != nil {
		return nil, err
	}
	tmp, err := s.browserTemp("download-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "file")
	defer func() { settle(part, filepath.Join(c.Root, path), err) }()
	started := make(chan string, 1)
	done := make(chan error, 1)
	claimed := false // both callbacks run on the UI thread
	tab.downloads.expect(func(e *mygo.DownloadEvent) bool {
		if claimed {
			return false
		}
		claimed = true
		e.Path = part
		started <- e.SuggestedName
		return true
	})
	defer tab.downloads.expect(nil)
	page := tab.view.Page()
	offDone := page.OnDownloadDone(func(d *mygo.Download) {
		if d.Path == part {
			select {
			case done <- d.Err:
			default:
			}
		}
	})
	defer offDone()
	defer tab.downloads.listen(part, done)()
	click := c
	click.Op, click.Path = "click", ""
	if _, err := browserctl.Run(ctx, page, click, approved); err != nil {
		return nil, err
	}
	wait := time.NewTimer(downloadStart)
	defer wait.Stop()
	var suggested string
	select {
	case suggested = <-started:
	case <-wait.C:
		return nil, errors.New("点击后 10 秒内没有开始下载；之后才开始的会另外问用户")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case err := <-done:
		if err != nil {
			return nil, fmt.Errorf("下载失败：%w", err)
		}
	case <-ctx.Done():
		return nil, errors.New("下载没有完成，文件未保存")
	}
	if err := keepDownload(c.Root, path, part); err != nil {
		return nil, err
	}
	return map[string]string{"path": filepath.Join(c.Root, path), "suggestedName": suggested}, nil
}

// browserToolName is the op of a browser tool call, or "": runtimes put the
// server's name before the tool's, as mcp__alcove-browser__browser_fill.
func browserToolName(tool string) string {
	tool = strings.ToLower(tool)
	if i := strings.LastIndex(tool, "__"); i >= 0 {
		if !strings.Contains(tool[:i], "alcove-browser") {
			return ""
		}
		tool = tool[i+2:]
	}
	op, ok := strings.CutPrefix(tool, "browser_")
	if !ok || browserVerbs[op] == "" {
		return ""
	}
	return op
}

var browserVerbs = map[string]string{
	"goto": "打开网页", "tab_create": "打开网页", "back": "后退", "forward": "前进", "reload": "重新加载",
	"snapshot": "阅读页面", "get": "阅读页面", "is": "阅读页面", "find": "查找元素",
	"click": "点击", "dblclick": "双击", "mouse_click": "点击", "mouse_down": "按下鼠标", "mouse_up": "松开鼠标",
	"mouse_move": "移动鼠标", "hover": "悬停", "highlight": "圈出元素", "drag": "拖动",
	"fill": "输入", "type": "输入", "inserttext": "输入", "clear": "清空输入框", "select_all": "全选", "focus": "聚焦元素",
	"check": "勾选", "uncheck": "取消勾选", "select": "选择", "keypress": "按键", "upload": "上传文件", "download": "下载文件",
	"scroll": "滚动页面", "scrollintoview": "滚动页面", "mouse_wheel": "滚动页面", "wait": "等待页面",
	"screenshot": "截图", "full_screenshot": "截图", "pdf": "存为 PDF", "eval": "执行脚本",
	"cookie_get": "读取 Cookie", "cookie_set": "设置 Cookie", "cookie_delete": "删除 Cookie",
	"storage_local_get": "读取网页存储", "storage_local_set": "写入网页存储", "storage_local_clear": "清空网页存储",
	"storage_session_get": "读取网页存储", "storage_session_set": "写入网页存储", "storage_session_clear": "清空网页存储",
	"capture_start": "开始记录页面", "capture_stop": "停止记录页面", "console": "查看控制台", "network": "查看网络请求",
	"tab_list": "查看标签页", "tab_current": "查看标签页", "tab_show": "查看标签页", "tab_switch": "切换标签页", "tab_close": "关闭标签页",
	"tab_label": "给标签页起名", "dialog": "应答网页提示", "viewport": "调整网页尺寸",
	"clipboard_read": "读取剪贴板", "clipboard_write": "写入剪贴板",
}

// browserSummary is the line of a browser call: what it acted on. Values
// typed into fields, stored or set as cookies stay out: they may be secret.
func browserSummary(e events.Entry) (string, bool) {
	op := browserToolName(e.ToolName)
	if op == "" {
		return "", false
	}
	var c browserctl.Command
	if json.Unmarshal([]byte(e.Args), &c) != nil {
		return "", true
	}
	for _, s := range []string{c.URL, c.Element, c.Selector, c.From, c.Key, c.Name, c.Expression, c.Label, c.Page} {
		if s != "" {
			return oneLine(s), true
		}
	}
	if op == "find" {
		return oneLine(c.Value), true
	}
	// The rest, and a plugin's tool of the same name, as any tool's.
	return "", op == "inserttext"
}
