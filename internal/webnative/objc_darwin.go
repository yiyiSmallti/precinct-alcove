package webnative

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type (
	nsPoint struct{ X, Y float64 }
	nsSize  struct{ Width, Height float64 }
	nsRect  struct {
		Origin nsPoint
		Size   nsSize
	}
)

var (
	getInstanceMethod func(cls objc.Class, sel objc.SEL) uintptr
	setImplementation func(method uintptr, imp objc.IMP) objc.IMP
	methodTypes       func(method uintptr) uintptr
	poolPush          func() uintptr
	poolPop           func(uintptr)

	runtimeOnce sync.Once
	runtimeOK   bool
)

// loadRuntime finds what package objc leaves out of the runtime. MyGo has
// loaded the frameworks by the time there is a web view.
func loadRuntime() bool {
	runtimeOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&getInstanceMethod, lib, "class_getInstanceMethod")
		purego.RegisterLibFunc(&setImplementation, lib, "method_setImplementation")
		purego.RegisterLibFunc(&methodTypes, lib, "method_getTypeEncoding")
		purego.RegisterLibFunc(&poolPush, lib, "objc_autoreleasePoolPush")
		purego.RegisterLibFunc(&poolPop, lib, "objc_autoreleasePoolPop")
		runtimeOK = true
	})
	return runtimeOK
}

func sel(name string) objc.SEL { return objc.RegisterName(name) }

func send(id objc.ID, name string, args ...any) objc.ID { return id.Send(sel(name), args...) }

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func pool(fn func()) {
	p := poolPush()
	defer poolPop(p)
	fn()
}

func responds(id objc.ID, name string) bool {
	return id != 0 && objc.Send[bool](id, sel("respondsToSelector:"), sel(name))
}

func nsString(s string) objc.ID {
	if s == "" {
		return send(class("NSString"), "string")
	}
	b := []byte(s)
	id := send(send(class("NSString"), "alloc"), "initWithBytes:length:encoding:", unsafe.Pointer(&b[0]), uint(len(b)), uint(4))
	return send(id, "autorelease")
}

func goString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	p := objc.Send[*byte](s, sel("UTF8String"))
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

// patch replaces the method of cls named name, its own or one it inherits,
// and returns what it was, 0 when there is none.
func patch(cls objc.Class, name string, fn any) uintptr {
	m := getInstanceMethod(cls, sel(name))
	if m == 0 {
		return 0
	}
	return uintptr(setImplementation(m, objc.NewIMP(fn)))
}

// callBlock invokes a block made in Objective-C.
func callBlock(block uintptr, args ...uintptr) {
	if block == 0 {
		return
	}
	invoke := *(*uintptr)(unsafe.Add(*(*unsafe.Pointer)(unsafe.Pointer(&block)), 16))
	purego.SyscallN(invoke, append([]uintptr{block}, args...)...)
}
