// Package iui runs the Intelligent UI blocks (```ui) of replies: Markdown,
// JSX and state in JavaScript, which the model writes for one answer.
//
// IntelligentUI/core.js compiles and runs a block and the phones load the
// same file. Here it runs in goja, an interpreter in Go: the block's code
// gets the language and nothing else, no network, files, timers or host
// objects, and is stopped when it runs too long. What comes out is a tree
// of plain data the shell draws with native views.
package iui

import (
	_ "embed"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed IntelligentUI/core.js
var core string

// Languages are the fences a block is written in.
var Languages = []string{"ui", "intelligent-ui"}

// maxRun bounds one compile or one handler of a block's own code.
const maxRun = 500 * time.Millisecond

var errSlow = errors.New("运行时间太长，已停止")

var compiled = sync.OnceValues(func() (*goja.Program, error) {
	return goja.Compile("core.js", core, true)
})

// Node is one component to draw: its type, a key that holds while the block
// changes, its properties and its children. A property onX is the number to
// Invoke.
type Node struct {
	Type  string         `json:"t"`
	Key   string         `json:"k"`
	Props map[string]any `json:"p"`
	Kids  []*Node        `json:"c"`
}

// Result is what a step of a block leaves.
type Result struct {
	Tree  []*Node `json:"tree"`
	Error string  `json:"error"`
	Ask   string  `json:"ask"` // words for the user's draft
}

// Program is one block. It is not safe for concurrent use.
type Program struct {
	vm             *goja.Runtime
	update, invoke goja.Callable
}

// New starts an empty block.
func New() (*Program, error) {
	code, err := compiled()
	if err != nil {
		return nil, err
	}
	vm := goja.New()
	vm.SetMaxCallStackSize(1024)
	if _, err := vm.RunProgram(code); err != nil {
		return nil, err
	}
	v, err := vm.RunString("IntelligentUI.create()")
	if err != nil {
		return nil, err
	}
	p := &Program{vm: vm}
	obj := v.ToObject(vm)
	p.update, _ = goja.AssertFunction(obj.Get("update"))
	p.invoke, _ = goja.AssertFunction(obj.Get("invoke"))
	return p, nil
}

// Update takes the block's source so far; streaming while more is coming.
func (p *Program) Update(src string, streaming bool) (Result, error) {
	return p.run(p.update, src, streaming)
}

// Invoke runs a handler of the tree, by its number.
func (p *Program) Invoke(id int, args ...any) (Result, error) {
	return p.run(p.invoke, id, args)
}

func (p *Program) run(fn goja.Callable, args ...any) (res Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("界面代码出错")
		}
	}()
	vals := make([]goja.Value, len(args))
	for i, a := range args {
		if list, ok := a.([]any); ok {
			vals[i] = p.vm.NewArray(list...)
			continue
		}
		vals[i] = p.vm.ToValue(a)
	}
	// Interrupt can land after the call returned: the timer is stopped, or
	// waited for, before the flag is cleared.
	fired := make(chan struct{})
	timer := time.AfterFunc(maxRun, func() { p.vm.Interrupt(errSlow); close(fired) })
	v, err := fn(goja.Undefined(), vals...)
	if !timer.Stop() {
		<-fired
	}
	p.vm.ClearInterrupt()
	if err != nil {
		var stop *goja.InterruptedError
		if errors.As(err, &stop) {
			return res, errSlow
		}
		return res, err
	}
	err = json.Unmarshal([]byte(v.String()), &res)
	return res, err
}
