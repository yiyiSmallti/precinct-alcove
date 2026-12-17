package shell

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/editorhost"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// webEditFixture opens a .board file in a plugin's web editor.
func webEditFixture(t *testing.T, text string) (*Shell, *ui.Tester, *wsView, *filePreviewState, *fileEdit, *editorhost.Session, string) {
	t.Helper()
	s, tt := newShell(t)
	t.Cleanup(s.ClosePreviewServer)
	t.Cleanup(s.CloseEdits)
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.board": text, "b.txt": "b\n"})
	file := filepath.Join(dir, "a.board")
	openTreeFile(t, tt, "a.board")
	until(t, tt, s, func() bool {
		return s.previewOf(v) != nil && s.previewOf(v).path == file && !s.previewOf(v).starting
	})
	store := t.TempDir()
	if err := os.WriteFile(filepath.Join(store, "index.html"), []byte("<html></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := host.Installed{Name: "board", StoreDir: store, Targets: []string{workspace.Personal}, Contributes: &pkg.Contributions{
		Editors: []pkg.CustomEditor{{Named: pkg.Named{ID: "b", Title: "看板编辑器"}, FileMatch: pkg.FileMatch{Extensions: []string{".board"}}, Entry: "index.html"}}}}
	s.mu.Lock()
	s.plugins = []host.Installed{rec}
	got, ed := s.webEditor(v, file)
	fp := s.previewOf(v)
	if ed == nil {
		s.mu.Unlock()
		t.Fatal("no web editor")
	}
	s.beginWebEdit(v, fp, got, ed, false)
	s.mu.Unlock()
	soon(t, s, "the web editor opens", func() bool { return fp.edit != nil && fp.edit.web != nil })
	s.mu.Lock()
	e := fp.edit
	sess := e.web.sess
	base := sess.Base()
	s.mu.Unlock()
	return s, tt, v, fp, e, sess, base
}

// serveHeldDocument acts as the plugin's page: it keeps held until a flush
// event, then submits it and answers the flush.
func serveHeldDocument(t *testing.T, sess *editorhost.Session, held string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	base := sess.Base()
	res, err := http.Get(base + "document")
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Version uint64 `json:"version"`
		Seq     uint64 `json:"seq"`
	}
	if err := json.Unmarshal([]byte(res.Header.Get("X-Document")), &info); err != nil {
		res.Body.Close()
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	version := info.Version
	go func() {
		after := info.Seq
		for {
			req, err := http.NewRequestWithContext(ctx, "GET", base+"events?after="+strconv.FormatUint(after, 10), nil)
			if err != nil {
				return
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return
			}
			var events []struct {
				Seq  uint64
				Type string
				ID   uint64
			}
			if json.Unmarshal(body, &events) != nil {
				continue
			}
			for _, ev := range events {
				if ev.Seq > after {
					after = ev.Seq
				}
				if ev.Type != "flush" {
					continue
				}
				er, err := http.Post(base+"edit?base="+strconv.FormatUint(version, 10), "text/plain", strings.NewReader(held))
				if err == nil {
					if er.StatusCode == http.StatusOK {
						version++
					}
					er.Body.Close()
				}
				fr, err := http.Post(base+"flushed?id="+strconv.FormatUint(ev.ID, 10), "text/plain", strings.NewReader(""))
				if err == nil {
					fr.Body.Close()
				}
			}
		}
	}()
	time.Sleep(30 * time.Millisecond)
}

func waitShort(t *testing.T, s *Shell, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		ok := cond()
		s.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestDiscardCancelsSaveWaitingForHook(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		s, tt := editorShell(t, app.EditorSettings{})
		v, dir := editWS(t, s, tt, map[string]string{"a.txt": "旧\n"})
		fp := editFile(t, s, tt, v, dir, "a.txt")
		put(s, fp, "新\n")
		asked := make(chan mesh.PluginSaveHookRequest, 1)
		answer := make(chan mesh.PluginSaveHookResponse, 1)
		var once sync.Once
		release := func() {
			once.Do(func() {
				select {
				case answer <- mesh.PluginSaveHookResponse{Text: "改写\n"}:
				default:
				}
			})
		}
		t.Cleanup(release)
		s.mu.Lock()
		s.plugins = []host.Installed{guardPlugin("deny")}
		s.ext.saveHookCall = func(context.Context, mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error) {
			asked <- mesh.PluginSaveHookRequest{}
			return <-answer, nil
		}
		e := fp.edit
		s.saveFile(v, fp, saveAsk{})
		s.closeFileTab(v, s.sideOf(v), fileTabID(fp.path))
		s.mu.Unlock()
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Fatal("the save hook was not asked")
		}
		waitShort(t, s, "the close prompt", func() bool { return fp.edit != nil && fp.edit.next != nil })
		tt.Frame()
		click(t, tt, "放弃修改")
		release()
		waitShort(t, s, "the save to settle", func() bool { return !e.saving })
		if got := onDisk(t, fp); got != "旧\n" {
			t.Fatalf("discarded save wrote %q", got)
		}
	})

	t.Run("web", func(t *testing.T) {
		s, tt, v, fp, e, _, base := webEditFixture(t, "一")
		tt.Frame()
		doPost(t, base+"edit?base=1", "二")
		asked := make(chan struct{}, 1)
		answer := make(chan mesh.PluginSaveHookResponse, 1)
		var once sync.Once
		release := func() {
			once.Do(func() {
				select {
				case answer <- mesh.PluginSaveHookResponse{Text: "二！"}:
				default:
				}
			})
		}
		t.Cleanup(release)
		s.mu.Lock()
		s.plugins = []host.Installed{guardPlugin("deny")}
		s.ext.saveHookCall = func(context.Context, mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error) {
			asked <- struct{}{}
			return <-answer, nil
		}
		s.saveFile(v, fp, saveAsk{})
		s.closeFileTab(v, s.sideOf(v), fileTabID(fp.path))
		s.mu.Unlock()
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Fatal("the save hook was not asked")
		}
		waitShort(t, s, "the close prompt", func() bool { return fp.edit != nil && fp.edit.next != nil })
		tt.Frame()
		click(t, tt, "放弃修改")
		release()
		waitShort(t, s, "the save to settle", func() bool { return !e.saving })
		if got := onDisk(t, fp); got != "一" {
			t.Fatalf("discarded web save wrote %q", got)
		}
	})
}

func TestWebEditFlushesBeforeDecidingUnsaved(t *testing.T) {
	for _, action := range []string{"done", "close", "switch"} {
		t.Run(action, func(t *testing.T) {
			s, tt, v, fp, e, sess, base := webEditFixture(t, "一")
			serveHeldDocument(t, sess, "二")
			tt.Frame()
			s.mu.Lock()
			dirty := e.dirty()
			s.mu.Unlock()
			if dirty {
				t.Fatal("the held change reached the session before the flush")
			}
			switch action {
			case "done":
				click(t, tt, "完成")
			case "close":
				click(t, tt, "关闭「a.board」")
			case "switch":
				click(t, tt, "b.txt")
			}
			waitShort(t, s, "the unsaved prompt", func() bool {
				return fp.edit != nil && fp.edit.next != nil || fp.edit == nil || s.previewOf(v) != fp
			})
			tt.Frame()
			s.mu.Lock()
			prompt := fp.edit != nil && fp.edit.next != nil && s.previewOf(v) == fp
			s.mu.Unlock()
			if !prompt {
				t.Fatal("the page's held change was dropped without asking")
			}
			if !tt.HasText("有未保存的修改") {
				t.Fatalf("the prompt is not shown; texts: %v", tt.Texts())
			}
			_ = base
		})
	}
}

func TestWebEditStaysOpenAcrossDevices(t *testing.T) {
	s, _, v, fp, e, sess, base := webEditFixture(t, "一")
	showDevice(t, s, "B", app.Settings{})
	time.Sleep(1300 * time.Millisecond) // the watcher ticks once meanwhile
	res, err := http.Get(base + "document")
	if err != nil {
		t.Fatalf("the page cannot be read after switching device: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "一" {
		t.Fatalf("read after switching device: %d %q", res.StatusCode, body)
	}
	doPost(t, base+"edit?base=1", "二")
	s.mu.Lock()
	alive := fp.edit == e && s.webEditBase(base) == base
	s.restoreLocalLocked()
	s.mu.Unlock()
	if !alive {
		t.Fatal("the web editor was closed while another device was shown")
	}
	time.Sleep(2100 * time.Millisecond) // the test read is not a polling page
	s.mu.Lock()
	s.saveFile(v, fp, saveAsk{})
	s.mu.Unlock()
	waitShort(t, s, "the web edit to save after returning", func() bool { return !e.saving && !e.dirty() })
	if got := onDisk(t, fp); got != "二" {
		t.Fatalf("after returning the save wrote %q", got)
	}
	_ = sess
}

type fakeEditorPage struct {
	url       string
	destroyed bool
	check     func()
}

func (p *fakeEditorPage) IsDestroyed() bool { return p.destroyed }
func (p *fakeEditorPage) URL() string       { return p.url }
func (p *fakeEditorPage) Destroy() {
	if p.check != nil {
		p.check()
	}
	p.destroyed = true
}

func TestClosedWebEditPageLeavesItsAddress(t *testing.T) {
	s, _ := newShell(t)
	const base = "http://127.0.0.1:1/token/"
	s.ext.webBases.Store(base, true)
	page := &fakeEditorPage{url: base + "files/ed/index.html"}
	page.check = func() {
		if s.webEditBase(page.url) != base {
			t.Fatal("the base was no longer confined before the page was destroyed")
		}
	}
	if !s.retireWebPage(base, "", page) || !page.destroyed {
		t.Fatal("the page at the editor address was not destroyed")
	}
	// Once the page left the address, nothing is done to it.
	other := &fakeEditorPage{url: "about:blank"}
	if s.retireWebPage(base, "", other) || other.destroyed {
		t.Fatal("a page already elsewhere was destroyed")
	}
	if s.webEditBase(base) != base {
		t.Fatal("the base went before retireWebEdit took it out")
	}
	s.ext.webBases.Delete(base)
}
