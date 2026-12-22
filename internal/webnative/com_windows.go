package webnative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

// The methods used here, by their places in WebView2.h.
const (
	viewCallDevTools     = 36 // ICoreWebView2
	viewDevToolsReceiver = 42
	view4AddDownload     = 75 // ICoreWebView2_4
	receiverAdd          = 3  // ICoreWebView2DevToolsProtocolEventReceiver
	eventGetParams       = 3  // ICoreWebView2DevToolsProtocolEventReceivedEventArgs
	downloadGetOperation = 3  // ICoreWebView2DownloadStartingEventArgs
	operationGetTotal    = 12 // ICoreWebView2DownloadOperation
	operationGetReceived = 13
	operationGetPath     = 15
	operationCancel      = 18
	operationPause       = 19
	operationResume      = 20
)

var (
	iidView4        = windows.GUID{Data1: 0x20d02d59, Data2: 0x6df2, Data3: 0x42dc, Data4: [8]byte{0xbd, 0x06, 0xf9, 0x8a, 0x69, 0x4b, 0x13, 0x02}}
	iidMarshal      = windows.GUID{Data1: 0x00000003, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidAgileObject  = windows.GUID{Data1: 0x94ea2b94, Data2: 0xe9cc, Data3: 0x49e0, Data4: [8]byte{0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}}
	iidNoMarshal    = windows.GUID{Data1: 0xecc8691b, Data2: 0xc1db, Data3: 0x4dc0, Data4: [8]byte{0x85, 0x5e, 0x65, 0xf6, 0xc5, 0x51, 0xaf, 0x49}}
	errDevToolsCall = errors.New("the web view refused the call")
)

// native is an address COM gave, as a pointer.
func native(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// method is the address of method i of a COM object. The calls themselves
// are written out where they are made: an address of Go memory becomes a
// uintptr only inside the call that takes it.
func method(obj uintptr, i int) uintptr {
	vtbl := *(*uintptr)(native(obj))
	return *(*uintptr)(unsafe.Add(native(vtbl), uintptr(i)*unsafe.Sizeof(uintptr(0))))
}

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func addRef(obj uintptr) { syscall.SyscallN(method(obj, 1), obj) }

func release(obj uintptr) {
	if obj != 0 {
		syscall.SyscallN(method(obj, 2), obj)
	}
}

// getPointer calls a getter that writes one pointer.
func getPointer(obj uintptr, i int) uintptr {
	var out uintptr
	if hr, _, _ := syscall.SyscallN(method(obj, i), obj, uintptr(unsafe.Pointer(&out))); failed(hr) {
		return 0
	}
	return out
}

func getInt64(obj uintptr, i int) int64 {
	var out int64
	if hr, _, _ := syscall.SyscallN(method(obj, i), obj, uintptr(unsafe.Pointer(&out))); failed(hr) {
		return 0
	}
	return out
}

// getString calls a getter that writes a string the caller frees.
func getString(obj uintptr, i int) string {
	p := getPointer(obj, i)
	if p == 0 {
		return ""
	}
	defer windows.CoTaskMemFree(native(p))
	return windows.UTF16PtrToString((*uint16)(native(p)))
}

// A handler is a COM object of one method, as WebView2's event and
// completion handlers are. All share one vtable: callbacks are never freed.
type handler struct {
	vtbl *[4]uintptr
	refs int32
	fn   func(a, b uintptr)
}

var (
	handlerMu sync.Mutex
	handlers  = map[uintptr]*handler{}

	handlerTable = sync.OnceValue(func() *[4]uintptr {
		return &[4]uintptr{
			syscall.NewCallback(func(this, iid, out uintptr) uintptr {
				const noInterface = 0x80004002
				switch *(*windows.GUID)(native(iid)) {
				case iidMarshal, iidAgileObject, iidNoMarshal:
					*(*uintptr)(native(out)) = 0
					return noInterface
				}
				*(*uintptr)(native(out)) = this
				handlerRef(this, 1)
				return 0
			}),
			syscall.NewCallback(func(this uintptr) uintptr { return uintptr(handlerRef(this, 1)) }),
			syscall.NewCallback(func(this uintptr) uintptr { return uintptr(handlerRef(this, -1)) }),
			syscall.NewCallback(func(this, a, b uintptr) uintptr {
				handlerMu.Lock()
				h := handlers[this]
				handlerMu.Unlock()
				if h != nil {
					h.fn(a, b)
				}
				return 0
			}),
		}
	})
)

func handlerRef(this uintptr, by int32) int32 {
	handlerMu.Lock()
	defer handlerMu.Unlock()
	h := handlers[this]
	if h == nil {
		return 0
	}
	if h.refs += by; h.refs <= 0 {
		delete(handlers, this)
		return 0
	}
	return h.refs
}

// withHandler gives call a handler, which lives on while COM holds it.
func withHandler(fn func(a, b uintptr), call func(h uintptr) uintptr) uintptr {
	h := &handler{vtbl: handlerTable(), refs: 1, fn: fn}
	p := uintptr(unsafe.Pointer(h))
	handlerMu.Lock()
	handlers[p] = h // keeps it reachable, and Go does not move it
	handlerMu.Unlock()
	defer handlerRef(p, -1)
	return call(p)
}

// devTools calls a method of the DevTools protocol and waits for its answer.
func devTools(ctx context.Context, v *mygo.WebView, name string, params any) (json.RawMessage, error) {
	type answer struct {
		data json.RawMessage
		err  error
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if params == nil {
		raw = []byte("{}")
	}
	done := make(chan answer, 1)
	sent := false
	mygo.RunOnMain(func() {
		view := handle(v)
		if view == 0 || ctx.Err() != nil {
			return
		}
		method16, err1 := windows.UTF16PtrFromString(name)
		params16, err2 := windows.UTF16PtrFromString(string(raw))
		if err1 != nil || err2 != nil {
			return
		}
		hr := withHandler(func(hr, text uintptr) {
			a := answer{}
			if text != 0 {
				a.data = json.RawMessage(windows.UTF16PtrToString((*uint16)(native(text))))
			}
			if failed(hr) {
				a.err = fmt.Errorf("%w: %s", errDevToolsCall, name)
			}
			done <- a
		}, func(h uintptr) uintptr {
			r, _, _ := syscall.SyscallN(method(view, viewCallDevTools), view, uintptr(unsafe.Pointer(method16)), uintptr(unsafe.Pointer(params16)), h)
			return r
		})
		sent = !failed(hr)
	})
	if !sent {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnsupported
	}
	select {
	case a := <-done:
		return a.data, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// onDevTools has fn hear of an event of the protocol, on the main thread,
// for as long as the page is there. Call it on the main thread.
func onDevTools(view uintptr, event string, fn func(params json.RawMessage)) error {
	name, err := windows.UTF16PtrFromString(event)
	if err != nil {
		return err
	}
	var receiver uintptr
	if hr, _, _ := syscall.SyscallN(method(view, viewDevToolsReceiver), view, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&receiver))); failed(hr) || receiver == 0 {
		return ErrUnsupported
	}
	defer release(receiver)
	var token int64
	if hr := withHandler(func(_, args uintptr) {
		fn(json.RawMessage(getString(args, eventGetParams)))
	}, func(h uintptr) uintptr {
		r, _, _ := syscall.SyscallN(method(receiver, receiverAdd), receiver, h, uintptr(unsafe.Pointer(&token)))
		return r
	}); failed(hr) {
		return ErrUnsupported
	}
	return nil
}
