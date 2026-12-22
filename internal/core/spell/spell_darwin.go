package spell

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const spellingType = 1 << 1 // NSTextCheckingTypeSpelling

type nsRange struct{ Location, Length uint }

var (
	load struct {
		sync.Once
		err     error
		checker objc.ID
		tag     int
	}
	selUTF8     = objc.RegisterName("UTF8String")
	selCount    = objc.RegisterName("count")
	selObject   = objc.RegisterName("objectAtIndex:")
	selRange    = objc.RegisterName("range")
	selRequest  = objc.RegisterName("requestCheckingOfString:range:types:options:inSpellDocumentWithTag:completionHandler:")
	selGuess    = objc.RegisterName("guessesForWordRange:inString:language:inSpellDocumentWithTag:")
	selLearn    = objc.RegisterName("learnWord:")
	selIgnore   = objc.RegisterName("ignoreWord:inSpellDocumentWithTag:")
	selLength   = objc.RegisterName("length")
	selAlloc    = objc.RegisterName("alloc")
	selInitUTF8 = objc.RegisterName("initWithUTF8String:")
	selNew      = objc.RegisterName("new")
	selRelease  = objc.RegisterName("release")
	selDrain    = objc.RegisterName("drain")
)

type mac struct{}

// Open returns the system's spell checker.
func Open() (System, error) {
	load.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			load.err = err
			return
		}
		class := objc.ID(objc.GetClass("NSSpellChecker"))
		if class == 0 {
			load.err = errors.New("NSSpellChecker is missing")
			return
		}
		load.checker = class.Send(objc.RegisterName("sharedSpellChecker"))
		load.tag = objc.Send[int](class, objc.RegisterName("uniqueSpellDocumentTag"))
		if load.checker == 0 {
			load.err = errors.New("no shared spell checker")
		}
	})
	return mac{}, load.err
}

// pooled runs fn in an autorelease pool of its own.
func pooled(fn func()) {
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(selNew)
	defer pool.Send(selDrain)
	fn()
}

func withString(s string, fn func(objc.ID)) {
	// A NUL would end the string early and shift what is found after it.
	str := objc.ID(objc.GetClass("NSString")).Send(selAlloc).Send(selInitUTF8, noNUL(s))
	if str == 0 {
		return
	}
	defer str.Send(selRelease)
	fn(str)
}

func (mac) Check(text string, done func([]Unit, error)) {
	sent := false
	pooled(func() {
		withString(text, func(str objc.ID) {
			var block objc.Block
			block = objc.NewBlock(func(_ objc.Block, _ int, results objc.ID, _ objc.ID, _ int) {
				defer block.Release()
				n := objc.Send[uint](results, selCount)
				units := make([]Unit, 0, n)
				for i := uint(0); i < n; i++ {
					r := objc.Send[nsRange](results.Send(selObject, i), selRange)
					units = append(units, Unit{int(r.Location), int(r.Length)})
				}
				// Off the system's queue.
				go done(units, nil)
			})
			sent = true
			load.checker.Send(selRequest, str, nsRange{0, objc.Send[uint](str, selLength)}, uint64(spellingType), objc.ID(0), load.tag, block)
		})
	})
	if !sent {
		go done(nil, errors.New("the text is not valid"))
	}
}

func (mac) Suggest(word string) (out []string) {
	pooled(func() {
		withString(word, func(str objc.ID) {
			list := load.checker.Send(selGuess, nsRange{0, objc.Send[uint](str, selLength)}, str, objc.ID(0), load.tag)
			if list == 0 {
				return
			}
			for i := uint(0); i < objc.Send[uint](list, selCount); i++ {
				out = append(out, goString(list.Send(selObject, i)))
			}
		})
	})
	return out
}

func (mac) Learn(word string) error {
	pooled(func() { withString(word, func(str objc.ID) { load.checker.Send(selLearn, str) }) })
	return nil
}

func (mac) Ignore(word string) error {
	pooled(func() { withString(word, func(str objc.ID) { load.checker.Send(selIgnore, str, load.tag) }) })
	return nil
}

func goString(str objc.ID) string {
	p := objc.Send[*byte](str, selUTF8)
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}
