package webnative

import (
	"errors"
	"os"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// MyGo's delegate hears of the page's dialogs and downloads. Its methods are
// wrapped: a page nobody asked about goes straight on to them.

// pageHooks are what was asked for one page. Main thread only.
type pageHooks struct {
	dialog  func(*Dialog) bool
	ended   func(path string, err error)
	network *recorder
}

var (
	hooks    = map[uintptr]*pageHooks{}
	hookOnce sync.Once
	hooked   bool
	// originals are the delegate's own methods, by name.
	originals = map[string]uintptr{}
	// deciding is the download whose place is being asked for.
	deciding objc.ID
	// transfers are the downloads that can be controlled, by their WKDownload.
	transfers = map[objc.ID]*transfer{}
)

func forward(self objc.ID, cmd objc.SEL, name string, args ...uintptr) {
	purego.SyscallN(originals[name], append([]uintptr{uintptr(self), uintptr(cmd)}, args...)...)
}

const (
	alertMethod   = "webView:runJavaScriptAlertPanelWithMessage:initiatedByFrame:completionHandler:"
	confirmMethod = "webView:runJavaScriptConfirmPanelWithMessage:initiatedByFrame:completionHandler:"
	promptMethod  = "webView:runJavaScriptTextInputPanelWithPrompt:defaultText:initiatedByFrame:completionHandler:"
	placeMethod   = "download:decideDestinationUsingResponse:suggestedFilename:completionHandler:"
	failedMethod  = "download:didFailWithError:resumeData:"
)

// hookDelegate wraps the methods, once, and returns the hooks of web.
func hookDelegate(web objc.ID) *pageHooks {
	hookOnce.Do(func() {
		cls := send(web, "UIDelegate").Class()
		if cls == 0 {
			return
		}
		wrap := func(name string, fn any) {
			if old := patch(cls, name, fn); old != 0 {
				originals[name] = old
			}
		}
		wrap(alertMethod, func(self objc.ID, cmd objc.SEL, web, message, frame objc.ID, done uintptr) {
			if !askPage(web, "alert", message, 0, done) {
				forward(self, cmd, alertMethod, uintptr(web), uintptr(message), uintptr(frame), done)
			}
		})
		wrap(confirmMethod, func(self objc.ID, cmd objc.SEL, web, message, frame objc.ID, done uintptr) {
			if !askPage(web, "confirm", message, 0, done) {
				forward(self, cmd, confirmMethod, uintptr(web), uintptr(message), uintptr(frame), done)
			}
		})
		wrap(promptMethod, func(self objc.ID, cmd objc.SEL, web, message, text, frame objc.ID, done uintptr) {
			if !askPage(web, "prompt", message, text, done) {
				forward(self, cmd, promptMethod, uintptr(web), uintptr(message), uintptr(text), uintptr(frame), done)
			}
		})
		wrap(placeMethod, func(self objc.ID, cmd objc.SEL, download, resp, suggested objc.ID, done uintptr) {
			before := deciding
			deciding = download
			forward(self, cmd, placeMethod, uintptr(download), uintptr(resp), uintptr(suggested), done)
			deciding = before
		})
		wrap(failedMethod, func(self objc.ID, cmd objc.SEL, download, nserr, resume objc.ID) {
			if t := transfers[download]; t != nil && t.stopping {
				return // it was paused or canceled, which says so itself
			}
			forward(self, cmd, failedMethod, uintptr(download), uintptr(nserr), uintptr(resume))
		})
		hooked = len(originals) == 5
	})
	if !hooked {
		return nil
	}
	h := hooks[uintptr(web)]
	if h == nil {
		h = &pageHooks{}
		hooks[uintptr(web)] = h
	}
	return h
}

func hook(v *mygo.WebView, set func(web objc.ID, h *pageHooks) error) error {
	err := ErrUnsupported
	mygo.RunOnMain(func() {
		id := handle(v)
		if id == 0 || !loadRuntime() {
			return
		}
		pool(func() {
			if h := hookDelegate(objc.ID(id)); h != nil {
				err = set(objc.ID(id), h)
			}
		})
	})
	return err
}

func onDialog(v *mygo.WebView, fn func(*Dialog) bool, _ func()) error {
	return hook(v, func(_ objc.ID, h *pageHooks) error { h.dialog = fn; return nil })
}

func askPage(web objc.ID, kind string, message, text objc.ID, done uintptr) bool {
	h := hooks[uintptr(web)]
	if h == nil || h.dialog == nil {
		return false
	}
	block := objc.Block(done).Copy()
	var once sync.Once
	d := &Dialog{Kind: kind, Message: goString(message), Default: goString(text)}
	d.Answer = func(accept bool, text string) {
		once.Do(func() {
			mygo.RunOnMain(func() {
				pool(func() {
					switch kind {
					case "alert":
						callBlock(uintptr(block))
					case "confirm":
						ok := uintptr(0)
						if accept {
							ok = 1
						}
						callBlock(uintptr(block), ok)
					default:
						var s objc.ID
						if accept {
							s = nsString(text)
						}
						callBlock(uintptr(block), uintptr(s))
					}
					block.Release()
				})
			})
		})
	}
	if h.dialog(d) {
		return true
	}
	once.Do(func() {}) // the system's own dialog answers it
	block.Release()
	return false
}

// The failure of a paused WKDownload never gets to MyGo.
func onlyPaused(*mygo.WebView, string, error) bool { return false }

func forget(v *mygo.WebView) {
	mygo.RunOnMain(func() {
		id := handle(v)
		if h := hooks[id]; h != nil && h.network != nil {
			h.network.stop(objc.ID(id))
		}
		delete(hooks, id)
		delete(held, id)
		for d, t := range transfers {
			if uintptr(t.web) == id {
				delete(transfers, d)
				send(d, "release")
			}
		}
	})
}

// --- downloads

// transfer is a WKDownload. WebKit has no pause: a download is canceled,
// which leaves what it takes to go on, and another one goes on from there.
type transfer struct {
	web      objc.ID
	path     string
	ended    func(string, error)
	download objc.ID // retained; 0 while paused
	request  objc.ID // retained, for a server that cannot go on in the middle
	resume   objc.ID // retained NSData, 0 when it starts over
	stopping bool
	over     bool
}

var errTransferOver = errors.New("the download is over")

func watchDownloads(v *mygo.WebView, ended func(string, error)) error {
	return hook(v, func(_ objc.ID, h *pageHooks) error { h.ended = ended; return nil })
}

func starting(v *mygo.WebView, path string) Transfer {
	if deciding == 0 || path == "" {
		return nil
	}
	id := handle(v)
	h := hooks[id]
	if h == nil || h.ended == nil {
		return nil
	}
	t := &transfer{web: objc.ID(id), path: path, ended: h.ended, request: send(send(deciding, "originalRequest"), "retain")}
	t.follow(deciding)
	return t
}

func (t *transfer) follow(download objc.ID) {
	t.download = send(download, "retain")
	transfers[download] = t
}

// drop lets go of the WKDownload.
func (t *transfer) drop() {
	if t.download != 0 {
		delete(transfers, t.download)
		send(t.download, "release")
		t.download = 0
	}
}

func (t *transfer) end(err error) {
	if t.over {
		return
	}
	t.over = true
	t.drop()
	send(t.request, "release")
	if t.resume != 0 {
		send(t.resume, "release")
		t.resume = 0
	}
	t.ended(t.path, err)
}

// stop ends the WKDownload and keeps what it takes to go on.
func (t *transfer) stop() error {
	done := make(chan error, 1)
	mygo.RunOnMain(func() {
		if t.over || t.download == 0 {
			done <- errTransferOver
			return
		}
		t.stopping = true
		var block objc.Block
		block = objc.NewBlock(func(_ objc.Block, data objc.ID) {
			if data != 0 {
				t.resume = send(data, "retain")
			}
			t.stopping = false
			t.drop()
			done <- nil
		})
		pool(func() { send(t.download, "cancel:", block) })
		block.Release()
	})
	return <-done
}

func (t *transfer) Pause() error { return t.stop() }

func (t *transfer) Cancel() error {
	err := ErrUnsupported
	paused := false
	mygo.RunOnMain(func() { paused = !t.over && t.download == 0 })
	if !paused {
		if err = t.stop(); err != nil {
			return err
		}
	}
	mygo.RunOnMain(func() { t.end(ErrCanceled) })
	os.Remove(t.path)
	return nil
}

func (t *transfer) Progress() (done, total int64) {
	mygo.RunOnMain(func() {
		if t.download != 0 && responds(t.download, "progress") {
			p := send(t.download, "progress")
			done, total = objc.Send[int64](p, sel("completedUnitCount")), objc.Send[int64](p, sel("totalUnitCount"))
		}
	})
	return max(done, 0), max(total, 0)
}

func (t *transfer) Resume() error {
	done := make(chan error, 1)
	mygo.RunOnMain(func() {
		if t.over || t.download != 0 || handleGone(t.web) {
			done <- errTransferOver
			return
		}
		block := objc.NewBlock(func(_ objc.Block, download objc.ID) {
			if download == 0 {
				done <- ErrUnsupported
				return
			}
			send(download, "setDelegate:", resumedDelegate())
			t.follow(download)
			done <- nil
		})
		pool(func() {
			if t.resume != 0 {
				send(t.web, "resumeDownloadFromResumeData:completionHandler:", t.resume, block)
				send(t.resume, "release")
				t.resume = 0
			} else {
				os.Remove(t.path)
				send(t.web, "startDownloadUsingRequest:completionHandler:", t.request, block)
			}
		})
		block.Release()
	})
	return <-done
}

func handleGone(web objc.ID) bool { return hooks[uintptr(web)] == nil }

var resumedDelegate = sync.OnceValue(func() objc.ID {
	byDownload := func(d objc.ID, fn func(*transfer)) {
		if t := transfers[d]; t != nil {
			fn(t)
		}
	}
	cls, err := objc.RegisterClass("AlcoveDownloadDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel(placeMethod), Fn: func(_ objc.ID, _ objc.SEL, d, resp, suggested objc.ID, done uintptr) {
			t := transfers[d]
			if t == nil {
				callBlock(done, 0)
				return
			}
			pool(func() { callBlock(done, uintptr(send(class("NSURL"), "fileURLWithPath:", nsString(t.path)))) })
		}},
		{Cmd: sel("downloadDidFinish:"), Fn: func(_ objc.ID, _ objc.SEL, d objc.ID) {
			byDownload(d, func(t *transfer) { t.end(nil) })
		}},
		{Cmd: sel(failedMethod), Fn: func(_ objc.ID, _ objc.SEL, d, nserr, resume objc.ID) {
			byDownload(d, func(t *transfer) {
				if !t.stopping {
					t.end(errors.New(goString(send(nserr, "localizedDescription"))))
				}
			})
		}},
	})
	if err != nil {
		return 0
	}
	return send(send(objc.ID(cls), "alloc"), "init")
})
