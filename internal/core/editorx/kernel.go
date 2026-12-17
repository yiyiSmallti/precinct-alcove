package editorx

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

//go:embed kernel_worker.py
var kernelWorker string

const maxKernelLine = 32 << 20

// Python is a Python on this computer.
type Python struct {
	Bin  string
	Args []string
}

func (p Python) String() string { return strings.Join(append([]string{p.Bin}, p.Args...), " ") }

// FindPython is the Python a notebook in dir runs with: the nearest virtual
// environment from its folder up to root, else the computer's own.
func FindPython(root, dir string) (Python, bool) {
	inEnv := filepath.Join("bin", "python")
	if runtime.GOOS == "windows" {
		inEnv = filepath.Join("Scripts", "python.exe")
	}
	for _, d := range foldersUp(root, dir) {
		for _, env := range []string{".venv", "venv"} {
			bin := filepath.Join(d, env, inEnv)
			if info, err := os.Stat(bin); err == nil && !info.IsDir() {
				return Python{Bin: bin}, true
			}
		}
	}
	if runtime.GOOS == "windows" {
		if bin, err := exec.LookPath("py"); err == nil {
			return Python{bin, []string{"-3"}}, true
		}
	}
	for _, name := range []string{"python3", "python"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		// Without the developer tools, the Mac's own python3 only offers to
		// install them; Windows' is a way to the store.
		if bin == "/usr/bin/python3" && runtime.GOOS == "darwin" && exec.Command("/usr/bin/xcode-select", "-p").Run() != nil {
			continue
		}
		if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(bin), `\windowsapps\`) {
			continue
		}
		return Python{Bin: bin}, true
	}
	return Python{}, false
}

// KernelEvent is something a kernel did.
type KernelEvent struct {
	Cell int    `json:"id"`
	Type string `json:"type"` // ready, stream, output, done, dead
	// Version is the Python's, of ready.
	Version string          `json:"version"`
	Name    string          `json:"name"`
	Text    string          `json:"text"` // a stream's text, or why it died
	Output  json.RawMessage `json:"output"`
	OK      bool            `json:"ok"`
	Count   int             `json:"count"`
}

// Kernel is a Python that runs cells one after another, keeping their
// variables.
type Kernel struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	in     io.WriteCloser
	closed bool
	done   chan struct{}
}

// StartKernel starts a Python in dir. on gets its events in order, on a
// goroutine of its own; the last is dead.
func StartKernel(py Python, dir string, on func(KernelEvent)) (*Kernel, error) {
	args := append(append([]string{}, py.Args...), "-u", "-X", "utf8", "-c",
		"import sys,json;exec(compile(json.loads(sys.stdin.buffer.readline()),'<alcove>','exec'))")
	cmd := exec.Command(py.Bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MPLBACKEND=Agg")
	errOut := &cappedBuffer{limit: 16 << 10}
	cmd.Stderr = errOut
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	proctree.OwnProcessGroup(cmd)
	proctree.NoWindow(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	proctree.Contain(cmd)
	k := &Kernel{cmd: cmd, in: in, done: make(chan struct{})}
	go func() {
		defer close(k.done)
		k.read(out, on)
		// Nothing more can come from it.
		_ = proctree.KillTree(cmd)
		err := cmd.Wait()
		k.mu.Lock()
		k.closed = true
		k.mu.Unlock()
		why := strings.TrimSpace(errOut.buf.String())
		if why == "" && err != nil {
			why = err.Error()
		}
		on(KernelEvent{Type: "dead", Text: why})
	}()
	if err := k.send(kernelWorker); err != nil {
		k.Close()
		return nil, err
	}
	return k, nil
}

func (k *Kernel) read(out io.Reader, on func(KernelEvent)) {
	r := bufio.NewReaderSize(out, 64<<10)
	var line []byte
	over := false
	for {
		part, err := r.ReadSlice('\n')
		if over = over || len(line)+len(part) > maxKernelLine; !over {
			line = append(line, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return
		}
		var ev KernelEvent
		if over {
			line = nil
		} else if json.Unmarshal(line, &ev) == nil && ev.Type != "" && ev.Type != "dead" {
			on(ev)
		}
		line, over = line[:0], false
	}
}

func (k *Kernel) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return errors.New("Python 已停止")
	}
	_, err = k.in.Write(append(b, '\n'))
	return err
}

// Run runs a cell's code after the ones before it. It may wait for the pipe:
// call it off the UI thread.
func (k *Kernel) Run(cell int, code string) error {
	return k.send(map[string]any{"id": cell, "code": code})
}

// Interrupt stops the running cell; the variables stay.
func (k *Kernel) Interrupt() error { return k.send(map[string]any{"interrupt": true}) }

// Close ends the Python and everything its cells started.
func (k *Kernel) Close() {
	_ = proctree.KillTree(k.cmd)
	<-k.done
}
