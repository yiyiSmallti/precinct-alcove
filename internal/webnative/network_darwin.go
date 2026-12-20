package webnative

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// recorder is a page's _resourceLoadDelegate, WebKit's own way to say what
// each page loads. It is private API, so it is asked for before it is used.
type recorder struct{ log requestLog }

func (r *recorder) stop(web objc.ID) {
	if responds(web, "_setResourceLoadDelegate:") {
		send(web, "_setResourceLoadDelegate:", objc.ID(0))
	}
}

func recordNetwork(v *mygo.WebView) error {
	return hook(v, func(web objc.ID, h *pageHooks) error {
		d := loadDelegate()
		if d == 0 || !responds(web, "_setResourceLoadDelegate:") {
			return ErrUnsupported
		}
		if h.network == nil {
			h.network = &recorder{}
			send(web, "_setResourceLoadDelegate:", d)
		}
		return nil
	})
}

func stopNetwork(v *mygo.WebView) {
	_ = hook(v, func(web objc.ID, h *pageHooks) error {
		if h.network != nil {
			h.network.stop(web)
			h.network = nil
		}
		return nil
	})
}

func logOf(v *mygo.WebView) (l *requestLog) {
	mygo.RunOnMain(func() {
		if h := hooks[handle(v)]; h != nil && h.network != nil {
			l = &h.network.log
		}
	})
	return l
}

func headersOf(dict objc.ID) []Header {
	if dict == 0 {
		return nil
	}
	keys := send(dict, "allKeys")
	var out []Header
	for i := range min(objc.Send[uint](keys, sel("count")), 200) {
		k := send(keys, "objectAtIndex:", i)
		out = append(out, Header{goString(k), clipHeader(goString(send(send(dict, "objectForKey:", k), "description")))})
	}
	sortHeaders(out)
	return out
}

func addressOf(url objc.ID) string {
	if url == 0 {
		return ""
	}
	u := goString(send(url, "absoluteString"))
	return u[:min(len(u), maxHeader)]
}

var loadDelegate = sync.OnceValue(func() objc.ID {
	on := func(web, info objc.ID, fn func(*requestLog, string)) {
		if h := hooks[uintptr(web)]; h != nil && h.network != nil {
			fn(&h.network.log, strconv.FormatUint(objc.Send[uint64](info, sel("resourceLoadID")), 10))
		}
	}
	received := func(r *Request, resp objc.ID) {
		if resp == 0 {
			return
		}
		r.MIME = goString(send(resp, "MIMEType"))
		if responds(resp, "statusCode") {
			r.Status = objc.Send[int](resp, sel("statusCode"))
			r.Received = headersOf(send(resp, "allHeaderFields"))
			for _, h := range r.Received {
				if strings.EqualFold(h.Name, "Content-Length") {
					r.Size, _ = strconv.ParseInt(h.Value, 10, 64)
				}
			}
		}
	}
	cls, err := objc.RegisterClass("AlcoveResourceLoadDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("webView:resourceLoad:didSendRequest:"), Fn: func(_ objc.ID, _ objc.SEL, web, info, req objc.ID) {
			on(web, info, func(l *requestLog, id string) {
				r := &Request{ID: id, URL: addressOf(send(req, "URL")), Method: goString(send(req, "HTTPMethod")), Start: time.Now(), Sent: headersOf(send(req, "allHTTPHeaderFields"))}
				l.add(r)
			})
		}},
		{Cmd: sel("webView:resourceLoad:didPerformHTTPRedirection:newRequest:"), Fn: func(_ objc.ID, _ objc.SEL, web, info, resp, req objc.ID) {
			on(web, info, func(l *requestLog, id string) {
				// What it was sent on to is a request of its own in the list.
				var next Request
				l.change(id, func(r *Request) {
					next = Request{ID: id, Start: time.Now()}
					received(r, resp)
					r.Took = time.Since(r.Start)
					r.ID = id + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
				})
				next.ID = id
				next.URL, next.Method, next.Sent = addressOf(send(req, "URL")), goString(send(req, "HTTPMethod")), headersOf(send(req, "allHTTPHeaderFields"))
				l.add(&next)
			})
		}},
		{Cmd: sel("webView:resourceLoad:didReceiveResponse:"), Fn: func(_ objc.ID, _ objc.SEL, web, info, resp objc.ID) {
			on(web, info, func(l *requestLog, id string) { l.change(id, func(r *Request) { received(r, resp) }) })
		}},
		{Cmd: sel("webView:resourceLoad:didCompleteWithError:response:"), Fn: func(_ objc.ID, _ objc.SEL, web, info, nserr, resp objc.ID) {
			on(web, info, func(l *requestLog, id string) {
				l.change(id, func(r *Request) {
					if r.Status == 0 {
						received(r, resp)
					}
					r.Took = max(time.Since(r.Start), time.Millisecond)
					if nserr != 0 {
						r.Failed = goString(send(nserr, "localizedDescription"))
					}
				})
			})
		}},
	})
	if err != nil {
		return 0
	}
	return send(send(objc.ID(cls), "alloc"), "init")
})

// responseBody reads the page's own copy: what its fetch or XMLHttpRequest
// got while the recording ran (KeepBodies), else what WebKit holds of the
// document and the files it is made of.
func responseBody(ctx context.Context, v *mygo.WebView, r Request) (Body, error) {
	b, err := bodyFromPage(ctx, v, r)
	if err == nil || r.Method != "GET" {
		return b, err
	}
	archive := make(chan func() (Body, error), 1)
	if err := onView(ctx, v, func(web objc.ID) error {
		const source = "_getMainResourceDataWithCompletionHandler:"
		if page, _, _ := strings.Cut(addressOf(send(web, "URL")), "#"); page == strings.SplitN(r.URL, "#", 2)[0] && responds(web, source) {
			block := objc.NewBlock(func(_ objc.Block, data, _ objc.ID) {
				b, err := dataBody(data, r.MIME)
				archive <- func() (Body, error) { return b, err }
			})
			send(web, source, block)
			block.Release()
			return nil
		}
		if !responds(web, "createWebArchiveDataWithCompletionHandler:") {
			return ErrNoBody
		}
		block := objc.NewBlock(func(_ objc.Block, data, _ objc.ID) {
			b, err := archived(data, r.URL)
			archive <- func() (Body, error) { return b, err }
		})
		send(web, "createWebArchiveDataWithCompletionHandler:", block)
		block.Release()
		return nil
	}); err != nil {
		return Body{}, err
	}
	select {
	case got := <-archive:
		return got()
	case <-ctx.Done():
		return Body{}, ctx.Err()
	}
}

// dataBody reads an NSData.
func dataBody(data objc.ID, mime string) (Body, error) {
	if data == 0 {
		return Body{}, ErrNoBody
	}
	size := objc.Send[uint](data, sel("length"))
	if !isText(mime) || size == 0 {
		return Body{Binary: size > 0}, nil
	}
	n := min(size, MaxBody)
	raw := unsafe.Slice(objc.Send[*byte](data, sel("bytes")), n)
	return clipBody(strings.ToValidUTF8(string(raw), "\uFFFD"), false, size > n), nil
}

// archived finds the file at url in a web archive, a property list.
func archived(data objc.ID, url string) (out Body, err error) {
	err = ErrNoBody
	if data == 0 {
		return
	}
	url, _, _ = strings.Cut(url, "#")
	get := func(d objc.ID, key string) objc.ID { return send(d, "objectForKey:", nsString(key)) }
	each := func(list objc.ID, fn func(objc.ID)) {
		if list != 0 {
			for i := range objc.Send[uint](list, sel("count")) {
				fn(send(list, "objectAtIndex:", i))
			}
		}
	}
	var look func(archive objc.ID)
	file := func(res objc.ID) {
		at, _, _ := strings.Cut(goString(get(res, "WebResourceURL")), "#")
		content := get(res, "WebResourceData")
		if err == nil || at != url || content == 0 {
			return
		}
		out, err = dataBody(content, goString(get(res, "WebResourceMIMEType")))
	}
	look = func(a objc.ID) {
		if a == 0 {
			return
		}
		file(get(a, "WebMainResource"))
		each(get(a, "WebSubresources"), file)
		each(get(a, "WebSubframeArchives"), look)
	}
	pool(func() {
		look(send(class("NSPropertyListSerialization"), "propertyListWithData:options:format:error:", data, uint(0), uintptr(0), uintptr(0)))
	})
	return
}

const engineKeepsBodies = false
