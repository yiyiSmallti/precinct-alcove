package editorx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Notebook represents a parsed Jupyter .ipynb document while preserving
// unknown top-level and cell-level fields on round-trip.
type Notebook struct {
	Cells         []NotebookCell             `json:"-"`
	Metadata      map[string]any             `json:"-"`
	NBFormat      int                        `json:"-"`
	NBFormatMinor int                        `json:"-"`
	Extra         map[string]json.RawMessage `json:"-"`
}

// NotebookCell is one cell in a Jupyter notebook.
type NotebookCell struct {
	ID             string                     `json:"-"`
	CellType       string                     `json:"-"` // "code", "markdown", "raw"
	Source         string                     `json:"-"`
	ExecutionCount *int                       `json:"-"`
	Outputs        []NotebookOutput           `json:"-"`
	Metadata       map[string]any             `json:"-"`
	Extra          map[string]json.RawMessage `json:"-"`
}

// NotebookOutput is one output entry of a code cell.
type NotebookOutput struct {
	OutputType     string                     `json:"output_type"`
	Name           string                     `json:"name,omitempty"`
	Text           string                     `json:"-"`
	Data           map[string]string          `json:"-"`
	EName          string                     `json:"ename,omitempty"`
	EValue         string                     `json:"evalue,omitempty"`
	Traceback      []string                   `json:"traceback,omitempty"`
	ExecutionCount *int                       `json:"execution_count,omitempty"`
	Metadata       map[string]any             `json:"metadata,omitempty"`
	Extra          map[string]json.RawMessage `json:"-"`
}

// NewEmptyNotebook creates a minimal nbformat 4.5 notebook with one code cell.
func NewEmptyNotebook() *Notebook {
	return &Notebook{
		NBFormat:      4,
		NBFormatMinor: 5,
		Metadata: map[string]any{
			"kernelspec": map[string]any{
				"display_name": "Python 3",
				"language":     "python",
				"name":         "python3",
			},
			"language_info": map[string]any{
				"name": "python",
			},
		},
		Cells: []NotebookCell{
			{ID: "cell-1", CellType: "code", Source: "", Metadata: map[string]any{}},
		},
	}
}

// ParseNotebook parses .ipynb JSON text into a Notebook.
func ParseNotebook(text string) (*Notebook, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return NewEmptyNotebook(), nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, fmt.Errorf("无法解析笔记本 JSON：%w", err)
	}
	nb := &Notebook{
		NBFormat:      4,
		NBFormatMinor: 5,
		Metadata:      map[string]any{},
		Extra:         map[string]json.RawMessage{},
	}
	for k, v := range raw {
		switch k {
		case "nbformat":
			_ = json.Unmarshal(v, &nb.NBFormat)
		case "nbformat_minor":
			_ = json.Unmarshal(v, &nb.NBFormatMinor)
		case "metadata":
			_ = json.Unmarshal(v, &nb.Metadata)
		case "cells":
			var rawCells []json.RawMessage
			if err := json.Unmarshal(v, &rawCells); err != nil {
				return nil, fmt.Errorf("无法解析单元列表：%w", err)
			}
			nb.Cells = make([]NotebookCell, 0, len(rawCells))
			for i, rc := range rawCells {
				cell, err := parseNotebookCell(rc, i)
				if err != nil {
					return nil, err
				}
				nb.Cells = append(nb.Cells, cell)
			}
		default:
			nb.Extra[k] = v
		}
	}
	if nb.NBFormat == 0 {
		nb.NBFormat = 4
	}
	if nb.Metadata == nil {
		nb.Metadata = map[string]any{}
	}
	return nb, nil
}

func parseNotebookCell(raw json.RawMessage, idx int) (NotebookCell, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return NotebookCell{}, fmt.Errorf("无法解析第 %d 个单元：%w", idx+1, err)
	}
	c := NotebookCell{
		CellType: "code",
		Metadata: map[string]any{},
		Extra:    map[string]json.RawMessage{},
	}
	for k, v := range m {
		switch k {
		case "id":
			_ = json.Unmarshal(v, &c.ID)
		case "cell_type":
			_ = json.Unmarshal(v, &c.CellType)
		case "source":
			c.Source = decodeNBText(v)
		case "execution_count":
			var ec *int
			if err := json.Unmarshal(v, &ec); err == nil {
				c.ExecutionCount = ec
			}
		case "metadata":
			_ = json.Unmarshal(v, &c.Metadata)
		case "outputs":
			var rawOuts []json.RawMessage
			if err := json.Unmarshal(v, &rawOuts); err == nil {
				c.Outputs = make([]NotebookOutput, 0, len(rawOuts))
				for _, ro := range rawOuts {
					c.Outputs = append(c.Outputs, parseNotebookOutput(ro))
				}
			}
		default:
			c.Extra[k] = v
		}
	}
	if c.ID == "" {
		c.ID = fmt.Sprintf("cell-%d", idx+1)
	}
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	return c, nil
}

func parseNotebookOutput(raw json.RawMessage) NotebookOutput {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	o := NotebookOutput{Extra: map[string]json.RawMessage{}}
	for k, v := range m {
		switch k {
		case "output_type":
			_ = json.Unmarshal(v, &o.OutputType)
		case "name":
			_ = json.Unmarshal(v, &o.Name)
		case "text":
			o.Text = decodeNBText(v)
		case "ename":
			_ = json.Unmarshal(v, &o.EName)
		case "evalue":
			_ = json.Unmarshal(v, &o.EValue)
		case "traceback":
			_ = json.Unmarshal(v, &o.Traceback)
		case "execution_count":
			var ec *int
			if err := json.Unmarshal(v, &ec); err == nil {
				o.ExecutionCount = ec
			}
		case "metadata":
			_ = json.Unmarshal(v, &o.Metadata)
		case "data":
			var rawData map[string]json.RawMessage
			if err := json.Unmarshal(v, &rawData); err == nil {
				o.Data = make(map[string]string, len(rawData))
				for mime, val := range rawData {
					o.Data[mime] = decodeNBText(val)
				}
			}
		default:
			o.Extra[k] = v
		}
	}
	return o
}

// decodeNBText accepts either a JSON string or an array of line strings, as
// used in nbformat source/text/data fields.
func decodeNBText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var lines []string
	if err := json.Unmarshal(raw, &lines); err == nil {
		return strings.Join(lines, "")
	}
	return ""
}

// encodeNBSource splits a string into nbformat's canonical line array.
func encodeNBSource(s string) []string {
	if s == "" {
		return []string{}
	}
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Serialize encodes the Notebook back to pretty-printed .ipynb JSON.
func (nb *Notebook) Serialize() (string, error) {
	top := make(map[string]any, len(nb.Extra)+4)
	for k, v := range nb.Extra {
		top[k] = v
	}
	cells := make([]map[string]any, 0, len(nb.Cells))
	for _, c := range nb.Cells {
		cm := make(map[string]any, len(c.Extra)+6)
		for k, v := range c.Extra {
			cm[k] = v
		}
		if c.ID != "" {
			cm["id"] = c.ID
		}
		cm["cell_type"] = c.CellType
		meta := c.Metadata
		if meta == nil {
			meta = map[string]any{}
		}
		cm["metadata"] = meta
		cm["source"] = encodeNBSource(c.Source)
		if c.CellType == "code" {
			cm["execution_count"] = c.ExecutionCount
			outs := make([]map[string]any, 0, len(c.Outputs))
			for _, o := range c.Outputs {
				om := make(map[string]any, len(o.Extra)+6)
				for k, v := range o.Extra {
					om[k] = v
				}
				om["output_type"] = o.OutputType
				switch o.OutputType {
				case "stream":
					om["name"] = o.Name
					om["text"] = encodeNBSource(o.Text)
				case "execute_result", "display_data":
					if o.OutputType == "execute_result" {
						om["execution_count"] = o.ExecutionCount
					}
					data := make(map[string]any, len(o.Data))
					for mime, val := range o.Data {
						if strings.HasPrefix(mime, "image/") {
							data[mime] = val
						} else {
							data[mime] = encodeNBSource(val)
						}
					}
					om["data"] = data
					if o.Metadata != nil {
						om["metadata"] = o.Metadata
					} else {
						om["metadata"] = map[string]any{}
					}
				case "error":
					om["ename"] = o.EName
					om["evalue"] = o.EValue
					tb := o.Traceback
					if tb == nil {
						tb = []string{}
					}
					om["traceback"] = tb
				}
				outs = append(outs, om)
			}
			cm["outputs"] = outs
		}
		cells = append(cells, cm)
	}
	top["cells"] = cells
	if nb.Metadata != nil {
		top["metadata"] = nb.Metadata
	} else {
		top["metadata"] = map[string]any{}
	}
	nf := nb.NBFormat
	if nf == 0 {
		nf = 4
	}
	top["nbformat"] = nf
	top["nbformat_minor"] = nb.NBFormatMinor

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(top); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// InsertCell inserts a new cell of cellType ("code" or "markdown") at index at.
func (nb *Notebook) InsertCell(at int, cellType string) int {
	if cellType != "markdown" && cellType != "raw" {
		cellType = "code"
	}
	if at < 0 {
		at = 0
	}
	if at > len(nb.Cells) {
		at = len(nb.Cells)
	}
	cell := NotebookCell{
		ID:       fmt.Sprintf("cell-%d", time.Now().UnixNano()),
		CellType: cellType,
		Metadata: map[string]any{},
	}
	nb.Cells = append(nb.Cells, NotebookCell{})
	copy(nb.Cells[at+1:], nb.Cells[at:])
	nb.Cells[at] = cell
	return at
}

// DeleteCell removes the cell at idx if valid.
func (nb *Notebook) DeleteCell(idx int) {
	if idx < 0 || idx >= len(nb.Cells) {
		return
	}
	nb.Cells = append(nb.Cells[:idx], nb.Cells[idx+1:]...)
}

// MoveCell swaps a cell from index from to index to.
func (nb *Notebook) MoveCell(from, to int) {
	if from < 0 || from >= len(nb.Cells) || to < 0 || to >= len(nb.Cells) || from == to {
		return
	}
	cell := nb.Cells[from]
	if from < to {
		copy(nb.Cells[from:to], nb.Cells[from+1:to+1])
	} else {
		copy(nb.Cells[to+1:from+1], nb.Cells[to:from])
	}
	nb.Cells[to] = cell
}

// SetCellType changes a cell between "code" and "markdown".
func (nb *Notebook) SetCellType(idx int, cellType string) {
	if idx < 0 || idx >= len(nb.Cells) {
		return
	}
	nb.Cells[idx].CellType = cellType
	if cellType != "code" {
		nb.Cells[idx].Outputs = nil
		nb.Cells[idx].ExecutionCount = nil
	}
}

// ClearOutputs clears outputs and execution count of one cell.
func (nb *Notebook) ClearOutputs(idx int) {
	if idx < 0 || idx >= len(nb.Cells) {
		return
	}
	nb.Cells[idx].Outputs = nil
	nb.Cells[idx].ExecutionCount = nil
}

// ClearAllOutputs clears outputs and execution counts of all cells.
func (nb *Notebook) ClearAllOutputs() {
	for i := range nb.Cells {
		nb.Cells[i].Outputs = nil
		nb.Cells[i].ExecutionCount = nil
	}
}

// FindPython locates a usable Python executable, preferring workspace virtual
// environments before falling back to PATH.
func FindPython(workspaceDir string) (bin string, prefixArgs []string, ok bool) {
	if workspaceDir != "" {
		var venvPaths []string
		if runtime.GOOS == "windows" {
			venvPaths = []string{
				filepath.Join(workspaceDir, ".venv", "Scripts", "python.exe"),
				filepath.Join(workspaceDir, "venv", "Scripts", "python.exe"),
			}
		} else {
			venvPaths = []string{
				filepath.Join(workspaceDir, ".venv", "bin", "python3"),
				filepath.Join(workspaceDir, ".venv", "bin", "python"),
				filepath.Join(workspaceDir, "venv", "bin", "python3"),
				filepath.Join(workspaceDir, "venv", "bin", "python"),
			}
		}
		for _, p := range venvPaths {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil, true
			}
		}
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil, true
		}
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("py"); err == nil {
			return p, []string{"-3"}, true
		}
	}
	return "", nil, false
}

// pythonWorkerScript is a zero-dependency stdlib Python loop that maintains
// persistent globals across cell executions and communicates via JSON lines.
const pythonWorkerScript = `
import ast, base64, io, json, sys, traceback
from contextlib import redirect_stdout, redirect_stderr

_real_in = sys.stdin
_real_out = sys.stdout
_ns = {"__name__": "__main__"}
_count = 0

def _capture_plots():
    outs = []
    if "matplotlib.pyplot" in sys.modules:
        try:
            plt = sys.modules["matplotlib.pyplot"]
            for num in list(plt.get_fignums()):
                fig = plt.figure(num)
                buf = io.BytesIO()
                fig.savefig(buf, format="png", bbox_inches="tight")
                outs.append({
                    "output_type": "display_data",
                    "data": {"image/png": base64.b64encode(buf.getvalue()).decode("ascii")},
                })
                plt.close(fig)
        except Exception:
            pass
    return outs

for _line in _real_in:
    _line = _line.strip()
    if not _line:
        continue
    try:
        _req = json.loads(_line)
    except Exception:
        continue
    _code = _req.get("code", "")
    _count += 1
    _out_buf = io.StringIO()
    _err_buf = io.StringIO()
    _outputs = []
    try:
        _tree = ast.parse(_code, filename="<cell>", mode="exec")
        _last_expr = None
        if _tree.body and isinstance(_tree.body[-1], ast.Expr):
            _last_expr = ast.Expression(_tree.body.pop().value)
        with redirect_stdout(_out_buf), redirect_stderr(_err_buf):
            if _tree.body:
                exec(compile(_tree, "<cell>", "exec"), _ns)
            if _last_expr is not None:
                _val = eval(compile(_last_expr, "<cell>", "eval"), _ns)
                if _val is not None:
                    _outputs.append({
                        "output_type": "execute_result",
                        "execution_count": _count,
                        "data": {"text/plain": repr(_val)},
                    })
    except Exception as _exc:
        _tb = traceback.format_exc().splitlines()
        _outputs.append({
            "output_type": "error",
            "ename": type(_exc).__name__,
            "evalue": str(_exc),
            "traceback": _tb,
        })
    _stdout_s = _out_buf.getvalue()
    _stderr_s = _err_buf.getvalue()
    _final = []
    if _stdout_s:
        _final.append({"output_type": "stream", "name": "stdout", "text": _stdout_s})
    if _stderr_s:
        _final.append({"output_type": "stream", "name": "stderr", "text": _stderr_s})
    _final.extend(_capture_plots())
    _final.extend(_outputs)
    _real_out.write(json.dumps({"execution_count": _count, "outputs": _final}, ensure_ascii=False) + "\n")
    _real_out.flush()
`

// PythonKernel runs notebook code cells in a persistent local Python process.
type PythonKernel struct {
	mu           sync.Mutex
	workDir      string
	pythonBin    string
	pythonArgs   []string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	reader       *bufio.Reader
	closed       bool
}

// NewPythonKernel creates a kernel bound to workDir (using local Python).
func NewPythonKernel(workDir string) (*PythonKernel, error) {
	bin, args, ok := FindPython(workDir)
	if !ok {
		return nil, errors.New("未在本机找到 Python（请安装 python3 或在工作区配置 .venv）")
	}
	return &PythonKernel{
		workDir:    workDir,
		pythonBin:  bin,
		pythonArgs: args,
	}, nil
}

// PythonPath returns the resolved Python binary path.
func (k *PythonKernel) PythonPath() string {
	if k == nil {
		return ""
	}
	return k.pythonBin
}

func (k *PythonKernel) ensureStarted() error {
	if k.cmd != nil && k.cmd.Process != nil {
		return nil
	}
	args := append([]string{}, k.pythonArgs...)
	args = append(args, "-u", "-c", pythonWorkerScript)
	cmd := exec.Command(k.pythonBin, args...)
	if k.workDir != "" {
		cmd.Dir = k.workDir
	}
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1", "MPLBACKEND=Agg")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	k.cmd = cmd
	k.stdin = stdin
	k.reader = bufio.NewReaderSize(stdout, 1<<20)
	return nil
}

// RunCell executes code in the persistent Python session and returns the
// execution count and parsed NotebookOutputs. Canceling ctx terminates the
// stuck process so the next run starts a fresh session.
func (k *PythonKernel) RunCell(ctx context.Context, code string) (int, []NotebookOutput, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return 0, nil, errors.New("内核已关闭")
	}
	if err := k.ensureStarted(); err != nil {
		return 0, nil, err
	}

	reqBytes, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return 0, nil, err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := k.stdin.Write(reqBytes); err != nil {
		k.stopLocked()
		return 0, nil, fmt.Errorf("发送到 Python 失败：%w", err)
	}

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	reader := k.reader
	go func() {
		line, rerr := reader.ReadString('\n')
		ch <- readRes{line: line, err: rerr}
	}()

	select {
	case <-ctx.Done():
		k.stopLocked()
		return 0, nil, ctx.Err()
	case res := <-ch:
		if res.err != nil {
			k.stopLocked()
			return 0, nil, fmt.Errorf("Python 内核已退出：%w", res.err)
		}
		var resp struct {
			ExecutionCount int               `json:"execution_count"`
			Outputs        []json.RawMessage `json:"outputs"`
		}
		if err := json.Unmarshal([]byte(res.line), &resp); err != nil {
			return 0, nil, fmt.Errorf("解析 Python 输出失败：%w", err)
		}
		outs := make([]NotebookOutput, 0, len(resp.Outputs))
		for _, ro := range resp.Outputs {
			outs = append(outs, parseNotebookOutput(ro))
		}
		return resp.ExecutionCount, outs, nil
	}
}

// Restart stops the current Python process; the next RunCell launches a clean one.
func (k *PythonKernel) Restart() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stopLocked()
}

// Close shuts down the Python worker permanently.
func (k *PythonKernel) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	k.stopLocked()
}

func (k *PythonKernel) stopLocked() {
	if k.stdin != nil {
		_ = k.stdin.Close()
		k.stdin = nil
	}
	if k.cmd != nil {
		if k.cmd.Process != nil {
			_ = k.cmd.Process.Kill()
		}
		_ = k.cmd.Wait()
		k.cmd = nil
	}
	k.reader = nil
}
