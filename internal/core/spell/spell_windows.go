package spell

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows Spell Checking API (spellcheck.h). Its objects live on one
// thread of their own, so a slow dictionary does not hold the window.

var (
	clsidSpellCheckerFactory = windows.GUID{Data1: 0x7AB36653, Data2: 0x1796, Data3: 0x484B, Data4: [8]byte{0xBD, 0xFA, 0xE7, 0x4F, 0x1D, 0xB7, 0xC1, 0xDC}}
	iidSpellCheckerFactory   = windows.GUID{Data1: 0x8E018A9D, Data2: 0x2415, Data3: 0x4677, Data4: [8]byte{0xBF, 0x08, 0x79, 0x4E, 0xA6, 0x1F, 0x94, 0xBB}}

	ole32            = windows.NewLazySystemDLL("ole32.dll")
	coCreateInstance = ole32.NewProc("CoCreateInstance")
)

// Places in the interfaces' tables, after IUnknown's three.
const (
	comRelease = 2

	factoryIsSupported = 4
	factoryCreate      = 5

	checkerCheck   = 4
	checkerSuggest = 5
	checkerAdd     = 6
	checkerIgnore  = 7

	enumNext = 3

	errorStart  = 3
	errorLength = 4
)

// com is a COM object: a pointer to its table of functions.
type com struct{ table *[32]uintptr }

func (o *com) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.table[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

func (o *com) release() {
	if o != nil {
		o.call(comRelease)
	}
}

func failed(hr uintptr) bool { return int32(hr) < 0 }

func hresult(what string, hr uintptr) error { return fmt.Errorf("%s: 0x%08X", what, uint32(hr)) }

type win struct {
	calls    chan func()
	checkers []*com // one a language, the user's own first
}

var opened struct {
	sync.Once
	w   *win
	err error
}

// Open returns the system's spell checker.
func Open() (System, error) {
	opened.Do(func() {
		w := &win{calls: make(chan func(), 64)}
		ready := make(chan error, 1)
		go w.run(ready)
		select {
		case opened.err = <-ready:
		case <-time.After(5 * time.Second):
			opened.err = errors.New("the spell checker did not start")
		}
		opened.w = w
	})
	if opened.err != nil {
		return nil, opened.err
	}
	return opened.w, nil
}

func (w *win) run(ready chan<- error) {
	runtime.LockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(1)) { // S_FALSE: already
		ready <- err
		return
	}
	var factory *com
	const inprocServer = 1
	hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidSpellCheckerFactory)), 0, inprocServer,
		uintptr(unsafe.Pointer(&iidSpellCheckerFactory)), uintptr(unsafe.Pointer(&factory)))
	if failed(hr) || factory == nil {
		ready <- hresult("CoCreateInstance", hr)
		return
	}
	for _, tag := range languages() {
		name, err := windows.UTF16PtrFromString(tag)
		if err != nil {
			continue
		}
		var ok int32
		if hr := factory.call(factoryIsSupported, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&ok))); failed(hr) || ok == 0 {
			continue
		}
		var c *com
		if hr := factory.call(factoryCreate, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&c))); !failed(hr) && c != nil {
			w.checkers = append(w.checkers, c)
		}
	}
	factory.release()
	if len(w.checkers) == 0 {
		ready <- errors.New("Windows 没有装可用的拼写词典")
		return
	}
	ready <- nil
	for fn := range w.calls {
		fn()
	}
}

// languages are the user's, and English, which names and code around any
// language are written in.
func languages() []string {
	tags, _ := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	out := make([]string, 0, len(tags)+1)
	seen := map[string]bool{}
	for _, t := range append(tags, "en-US") {
		// Two kinds of English would call each other's spellings wrong
		// nowhere, as a word is right when any knows it.
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func (w *win) Check(text string, done func([]Unit, error)) {
	go func() {
		w.calls <- func() {
			units, err := w.check(text)
			go done(units, err)
		}
	}()
}

// check finds what no language's dictionary knows.
func (w *win) check(text string) ([]Unit, error) {
	var wrong map[Unit]int
	var order []Unit
	p, err := windows.UTF16PtrFromString(noNUL(text))
	if err != nil {
		return nil, err
	}
	for i, c := range w.checkers {
		found, err := c.mistakes(p)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			wrong, order = map[Unit]int{}, found
		}
		for _, u := range found {
			wrong[u]++
		}
	}
	runtime.KeepAlive(p)
	out := order[:0]
	for _, u := range order {
		if wrong[u] == len(w.checkers) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (o *com) mistakes(text *uint16) ([]Unit, error) {
	var list *com
	if hr := o.call(checkerCheck, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(&list))); failed(hr) || list == nil {
		return nil, hresult("Check", hr)
	}
	defer list.release()
	var out []Unit
	for {
		var e *com
		if hr := list.call(enumNext, uintptr(unsafe.Pointer(&e))); hr != 0 || e == nil {
			return out, nil // S_FALSE: no more
		}
		var at, n uint32
		e.call(errorStart, uintptr(unsafe.Pointer(&at)))
		e.call(errorLength, uintptr(unsafe.Pointer(&n)))
		e.release()
		out = append(out, Unit{int(at), int(n)})
	}
}

// ask runs fn on the checker's thread and waits for it, not for long: a menu
// is about to open.
func (w *win) ask(fn func() error) error {
	done := make(chan error, 1)
	select {
	case w.calls <- func() { done <- fn() }:
	case <-time.After(400 * time.Millisecond):
		return errors.New("拼写检查正忙")
	}
	select {
	case err := <-done:
		return err
	case <-time.After(400 * time.Millisecond):
		return errors.New("拼写检查没有及时回应")
	}
}

func (w *win) Suggest(word string) []string {
	got := make(chan []string, 1)
	_ = w.ask(func() error {
		var out []string
		for _, c := range w.checkers {
			out = append(out, c.suggest(word)...)
		}
		got <- out
		return nil
	})
	select {
	case out := <-got:
		return out
	default:
		return nil
	}
}

func (o *com) suggest(word string) (out []string) {
	p, err := windows.UTF16PtrFromString(noNUL(word))
	if err != nil {
		return nil
	}
	var list *com
	if hr := o.call(checkerSuggest, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&list))); failed(hr) || list == nil {
		return nil
	}
	defer list.release()
	for len(out) < 8 {
		var s *uint16
		if hr := list.call(enumNext, 1, uintptr(unsafe.Pointer(&s)), 0); hr != 0 || s == nil {
			break
		}
		if v := windows.UTF16PtrToString(s); v != word {
			out = append(out, v)
		}
		windows.CoTaskMemFree(unsafe.Pointer(s))
	}
	return out
}

func (w *win) Learn(word string) error  { return w.tell(checkerAdd, word) }
func (w *win) Ignore(word string) error { return w.tell(checkerIgnore, word) }

// tell gives word to every dictionary, as check asks them all.
func (w *win) tell(method int, word string) error {
	p, err := windows.UTF16PtrFromString(noNUL(word))
	if err != nil {
		return err
	}
	return w.ask(func() error {
		for _, c := range w.checkers {
			if hr := c.call(method, uintptr(unsafe.Pointer(p))); failed(hr) {
				return hresult("spell", hr)
			}
		}
		return nil
	})
}
