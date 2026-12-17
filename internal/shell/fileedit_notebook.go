package shell

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

type notebookCellUI struct {
	id         string
	buf        *editor.Buffer
	st         *editor.State
	editingMD  bool
	lastSource string
}

type notebookEditState struct {
	workDir    string
	filePath   string
	sourceMode bool
	nb         *editorx.Notebook
	parseErr   string
	bufVersion uint64

	cellUIs map[string]*notebookCellUI
	images  map[string]ui.ImageSource

	mu         sync.Mutex
	kernel     *editorx.PythonKernel
	pythonInfo string
	runningIdx int // -1 when idle
	runCancel  context.CancelFunc
	runErr     string
}

func newNotebookEditState(workDir, filePath, raw string) *notebookEditState {
	ns := &notebookEditState{
		workDir:    workDir,
		filePath:   filePath,
		cellUIs:    map[string]*notebookCellUI{},
		images:     map[string]ui.ImageSource{},
		runningIdx: -1,
	}
	if bin, _, ok := editorx.FindPython(workDir); ok {
		ns.pythonInfo = filepath.Base(bin)
	} else {
		ns.pythonInfo = "未找到 Python"
	}
	ns.reparse(raw, 0)
	return ns
}

func (ns *notebookEditState) reparse(raw string, ver uint64) {
	nb, err := editorx.ParseNotebook(raw)
	if err != nil {
		ns.parseErr = err.Error()
		ns.nb = nil
	} else {
		ns.parseErr = ""
		ns.nb = nb
	}
	ns.bufVersion = ver
	ns.cellUIs = map[string]*notebookCellUI{}
}

func (ns *notebookEditState) close() {
	ns.mu.Lock()
	cancel := ns.runCancel
	ns.runCancel = nil
	k := ns.kernel
	ns.kernel = nil
	ns.runningIdx = -1
	ns.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if k != nil {
		k.Close()
	}
}

func (ns *notebookEditState) cellUIFor(c *editorx.NotebookCell, onRun func()) *notebookCellUI {
	uiCell, ok := ns.cellUIs[c.ID]
	if ok && uiCell != nil {
		// Sync buffer back into cell source if edited.
		cur := uiCell.buf.String()
		if cur != uiCell.lastSource {
			c.Source = cur
			uiCell.lastSource = cur
		}
		return uiCell
	}
	buf := editor.NewBuffer(c.Source)
	if c.CellType == "markdown" {
		buf.SetLanguage(editor.LanguageFor("cell.md"))
	} else {
		buf.SetLanguage(editor.LanguageFor("cell.py"))
	}
	st := &editor.State{
		Buffer:          buf,
		LineNumbers:     editor.LineNumbersOn,
		SoftWrap:        true,
		FitContent:      true,
		NoScrollPastEnd: true,
	}
	st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEnter && (ev.Mods == ui.Shift || ev.Mods == ui.Cmd) {
			if onRun != nil {
				onRun()
			}
			return true
		}
		return false
	}
	uiCell = &notebookCellUI{
		id:         c.ID,
		buf:        buf,
		st:         st,
		lastSource: c.Source,
	}
	ns.cellUIs[c.ID] = uiCell
	return uiCell
}

func (ns *notebookEditState) syncToBuffer(buf *editor.Buffer) {
	if ns.nb == nil || buf == nil {
		return
	}
	// Pull latest text from all active cell buffers.
	for i := range ns.nb.Cells {
		c := &ns.nb.Cells[i]
		if uiCell, ok := ns.cellUIs[c.ID]; ok {
			c.Source = uiCell.buf.String()
			uiCell.lastSource = c.Source
		}
	}
	data, err := ns.nb.Serialize()
	if err != nil {
		return
	}
	if data != buf.String() {
		buf.Edit(editor.Edit{Start: 0, End: buf.Len(), Text: data})
	}
	ns.bufVersion = buf.Version()
}

func (ns *notebookEditState) ensureKernel() (*editorx.PythonKernel, error) {
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if ns.kernel != nil {
		return ns.kernel, nil
	}
	k, err := editorx.NewPythonKernel(ns.workDir)
	if err != nil {
		return nil, err
	}
	ns.kernel = k
	ns.pythonInfo = filepath.Base(k.PythonPath())
	return k, nil
}

// runNotebookCell executes cell at idx (or a sequence of indices) in the
// background using the notebook's persistent local Python kernel.
func (s *Shell) runNotebookCells(v *wsView, fp *filePreviewState, e *fileEdit, indices []int) {
	ns := e.nbEdit
	if ns == nil || ns.nb == nil || len(indices) == 0 {
		return
	}
	ns.syncToBuffer(e.buf)

	ns.mu.Lock()
	if ns.runningIdx >= 0 {
		ns.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ns.runCancel = cancel
	ns.runErr = ""
	ns.runningIdx = indices[0]
	ns.mu.Unlock()

	wsID := v.ws.ID
	filePath := fp.path
	type cellTask struct {
		idx  int
		id   string
		code string
	}
	tasks := make([]cellTask, 0, len(indices))
	for _, idx := range indices {
		if idx >= 0 && idx < len(ns.nb.Cells) && ns.nb.Cells[idx].CellType == "code" {
			tasks = append(tasks, cellTask{
				idx:  idx,
				id:   ns.nb.Cells[idx].ID,
				code: ns.nb.Cells[idx].Source,
			})
		}
	}
	if len(tasks) == 0 {
		ns.mu.Lock()
		ns.runningIdx = -1
		ns.runCancel = nil
		ns.mu.Unlock()
		cancel()
		return
	}

	go func() {
		defer cancel()
		k, err := ns.ensureKernel()
		if err != nil {
			s.post(func() {
				ns.mu.Lock()
				ns.runningIdx = -1
				ns.runCancel = nil
				ns.runErr = err.Error()
				ns.mu.Unlock()
			})
			return
		}
		for _, task := range tasks {
			if ctx.Err() != nil {
				break
			}
			s.post(func() {
				ns.mu.Lock()
				ns.runningIdx = task.idx
				ns.mu.Unlock()
			})
			runCtx, runCancel := context.WithTimeout(ctx, 60*time.Second)
			count, outs, rerr := k.RunCell(runCtx, task.code)
			runCancel()

			if rerr != nil {
				errMsg := rerr.Error()
				s.post(func() {
					ns.mu.Lock()
					ns.runningIdx = -1
					ns.runCancel = nil
					ns.runErr = errMsg
					ns.mu.Unlock()
				})
				return
			}

			s.post(func() {
				curV := s.view(wsID)
				if curV == nil {
					return
				}
				curFP := s.previewOf(curV)
				if curFP == nil || curFP.path != filePath || curFP.edit != e || ns.nb == nil {
					return
				}
				for i := range ns.nb.Cells {
					if ns.nb.Cells[i].ID == task.id {
						c := count
						ns.nb.Cells[i].ExecutionCount = &c
						ns.nb.Cells[i].Outputs = outs
						break
					}
				}
				ns.syncToBuffer(e.buf)
			})
		}
		s.post(func() {
			ns.mu.Lock()
			ns.runningIdx = -1
			ns.runCancel = nil
			ns.mu.Unlock()
		})
	}()
}

// notebookEditBody renders the interactive Jupyter Notebook editor.
func (s *Shell) notebookEditBody(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	if ns == nil {
		return
	}
	if ns.bufVersion != e.buf.Version() && !ns.sourceMode {
		ns.reparse(e.buf.String(), e.buf.Version())
	}
	t := c.Theme()

	ns.mu.Lock()
	runningIdx := ns.runningIdx
	runErr := ns.runErr
	pyInfo := ns.pythonInfo
	ns.mu.Unlock()

	// Notebook toolbar
	ui.Row(c).Key("nb-toolbar").Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		modeCur := 0
		if ns.sourceMode {
			modeCur = 1
		}
		if segmentPick(c, pal, "nb-mode", "笔记本模式", &modeCur, "笔记本", "源码") {
			if modeCur == 0 {
				ns.sourceMode = false
				ns.reparse(e.buf.String(), e.buf.Version())
			} else {
				ns.syncToBuffer(e.buf)
				ns.sourceMode = true
				e.autofocus = true
			}
		}
		if ns.sourceMode {
			return
		}
		if ns.nb != nil {
			if runningIdx >= 0 {
				if smallButton(c, btnDanger, "停止运行").Clicked() {
					ns.mu.Lock()
					cancel := ns.runCancel
					ns.mu.Unlock()
					if cancel != nil {
						cancel()
					}
				}
			} else {
				if smallButton(c, btnPrimary, "全部运行").Tooltip("按顺序运行所有代码单元").Clicked() {
					var idxs []int
					for i, cell := range ns.nb.Cells {
						if cell.CellType == "code" {
							idxs = append(idxs, i)
						}
					}
					s.runNotebookCells(v, fp, e, idxs)
				}
			}
			if smallButton(c, btnGhost, "重启内核").Tooltip("重启本地 Python 进程并清空内存状态").Clicked() {
				ns.mu.Lock()
				if ns.kernel != nil {
					ns.kernel.Restart()
				}
				ns.runErr = ""
				ns.mu.Unlock()
				e.setStatus("已重启 Python 内核")
			}
			if smallButton(c, btnGhost, "清除输出").Clicked() {
				ns.nb.ClearAllOutputs()
				ns.syncToBuffer(e.buf)
			}
			if smallButton(c, btnGhost, "+ 代码").Clicked() {
				ns.nb.InsertCell(len(ns.nb.Cells), "code")
				ns.syncToBuffer(e.buf)
			}
			if smallButton(c, btnGhost, "+ Markdown").Clicked() {
				idx := ns.nb.InsertCell(len(ns.nb.Cells), "markdown")
				cell := &ns.nb.Cells[idx]
				uiCell := ns.cellUIFor(cell, nil)
				uiCell.editingMD = true
				ns.syncToBuffer(e.buf)
			}
		}
		ui.Spacer(c)
		tag(c, pal, "Python · "+pyInfo)
	})

	if ns.sourceMode {
		return
	}

	if runErr != "" {
		ui.Row(c).Shrink(0).Padding(8, 12).Gap(8).AlignItems(ui.Center).
			Background(pal.waitFill).BorderWidth(0, 0, 1, 0).BorderColor(pal.waitEdge).Children(func() {
			ui.Icon(c, icAlert).Size(14, 14).TextColor(t.Danger).Shrink(0)
			ui.Text(c, runErr).FontSize(12).TextColor(t.Text).Grow(1).MinWidth(0)
			if smallIconButton(c, pal, icClose, "关闭提示").Clicked() {
				ns.mu.Lock()
				ns.runErr = ""
				ns.mu.Unlock()
			}
		})
	}

	if ns.parseErr != "" || ns.nb == nil {
		ui.Column(c).Grow(1).Padding(24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, "无法解析笔记本："+ns.parseErr).FontSize(13).TextColor(t.Danger)
			if smallButton(c, btnSecondary, "切换到源码编辑").Clicked() {
				ns.sourceMode = true
			}
		})
		return
	}

	nb := ns.nb
	mdOpts := &markdown.Options{
		Theme:     &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge},
		LoadImage: markdown.FileImages(filepath.Dir(fp.path)),
		WrapCode:  true,
	}

	ui.Scroll(c).Key("nb-scroll").Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(12, 16).Gap(12).Children(func() {
			if len(nb.Cells) == 0 {
				ui.Column(c).Padding(24).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "这个笔记本还没有单元").FontSize(13).TextColor(t.TextMuted)
					if smallButton(c, btnPrimary, "添加代码单元").Clicked() {
						nb.InsertCell(0, "code")
						ns.syncToBuffer(e.buf)
					}
				})
				return
			}

			for i := 0; i < len(nb.Cells); i++ {
				cell := &nb.Cells[i]
				cellIdx := i
				isRunning := runningIdx == cellIdx
				uiCell := ns.cellUIFor(cell, func() {
					if cell.CellType == "code" {
						s.runNotebookCells(v, fp, e, []int{cellIdx})
					} else {
						if uc, ok := ns.cellUIs[cell.ID]; ok {
							uc.editingMD = false
						}
					}
				})
				// Detect live edits inside cell buffer and keep notebook JSON synced.
				if cur := uiCell.buf.String(); cur != uiCell.lastSource {
					cell.Source = cur
					uiCell.lastSource = cur
					ns.syncToBuffer(e.buf)
				}

				cardBox(c, pal, cardPlain).Key("nb-cell:" + cell.ID).Clip().Children(func() {
					// Cell header bar
					ui.Row(c).Padding(4, 12).Gap(4).AlignItems(ui.Center).
						Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
						badge := "Markdown"
						if cell.CellType == "code" {
							if isRunning {
								badge = "In [*]"
							} else if cell.ExecutionCount != nil {
								badge = fmt.Sprintf("In [%d]", *cell.ExecutionCount)
							} else {
								badge = "In [ ]"
							}
						} else if cell.CellType == "raw" {
							badge = "Raw"
						}
						ui.Text(c, badge).FontSize(11.5).Font(pal.mono).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
						if isRunning {
							ui.Spinner(c).Size(12, 12)
						}
						ui.Spacer(c)
						if cell.CellType == "code" {
							if smallUsableButton(c, btnSecondary, "运行", runningIdx < 0).Tooltip("运行此单元（Shift+Enter）").Clicked() {
								s.runNotebookCells(v, fp, e, []int{cellIdx})
							}
						} else if cell.CellType == "markdown" {
							lbl := "编辑"
							if uiCell.editingMD {
								lbl = "预览"
							}
							if smallButton(c, btnGhost, lbl).Clicked() {
								uiCell.editingMD = !uiCell.editingMD
							}
						}
						toggleLbl := "转 Markdown"
						nextType := "markdown"
						if cell.CellType != "code" {
							toggleLbl = "转代码"
							nextType = "code"
						}
						if smallButton(c, btnGhost, toggleLbl).Clicked() {
							nb.SetCellType(cellIdx, nextType)
							delete(ns.cellUIs, cell.ID)
							ns.syncToBuffer(e.buf)
						}
						if smallUsableButton(c, btnGhost, "上移", cellIdx > 0).Clicked() {
							nb.MoveCell(cellIdx, cellIdx-1)
							ns.syncToBuffer(e.buf)
						}
						if smallUsableButton(c, btnGhost, "下移", cellIdx < len(nb.Cells)-1).Clicked() {
							nb.MoveCell(cellIdx, cellIdx+1)
							ns.syncToBuffer(e.buf)
						}
						if smallButton(c, btnGhost, "下方插格").Clicked() {
							nb.InsertCell(cellIdx+1, "code")
							ns.syncToBuffer(e.buf)
						}
						if smallButton(c, btnGhost, "删除").Clicked() {
							delete(ns.cellUIs, cell.ID)
							nb.DeleteCell(cellIdx)
							ns.syncToBuffer(e.buf)
						}
					})

					// Cell body
					if cell.CellType == "markdown" && !uiCell.editingMD {
						mdRow := ui.Column(c).Padding(12).Cursor(ui.CursorPointer).Children(func() {
							src := strings.TrimSpace(cell.Source)
							if src == "" {
								ui.Text(c, "点击编辑 Markdown 单元…").FontSize(12.5).TextColor(pal.subtle)
							} else {
								markdown.View(c, cell.Source, mdOpts)
							}
						})
						if mdRow.Clicked() {
							uiCell.editingMD = true
						}
					} else {
						ui.Column(c).Padding(4).MinHeight(44).Children(func() {
							editor.View(c, uiCell.st).Grow(1)
						})
					}

					// Outputs for code cells
					if cell.CellType == "code" && len(cell.Outputs) > 0 {
						ui.Column(c).Padding(8, 12).Gap(8).
							Background(pal.content).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
							for oi, out := range cell.Outputs {
								ns.renderNotebookOutput(c, pal, cell.ID, oi, out)
							}
						})
					}
				})
			}
		})
	})
}

func (ns *notebookEditState) renderNotebookOutput(c *ui.Context, pal *palette, cellID string, outIdx int, out editorx.NotebookOutput) {
	t := c.Theme()
	switch out.OutputType {
	case "stream":
		col := t.Text
		if out.Name == "stderr" {
			col = t.Danger
		}
		ui.Text(c, strings.TrimRight(out.Text, "\n")).FontSize(12).Font(pal.mono).TextColor(col).Selectable()
	case "execute_result", "display_data":
		if pngB64 := strings.TrimSpace(out.Data["image/png"]); pngB64 != "" {
			imgKey := fmt.Sprintf("%s:%d:%d", cellID, outIdx, len(pngB64))
			img, ok := ns.images[imgKey]
			if !ok {
				if raw, err := base64.StdEncoding.DecodeString(pngB64); err == nil {
					if decoded, derr := ui.DecodeImage(raw); derr == nil {
						img = decoded
						ns.images[imgKey] = img
					}
				}
			}
			if img != nil {
				ui.Image(c, img).MaxWidthPercent(100)
			}
		}
		if txt := strings.TrimRight(out.Data["text/plain"], "\n"); txt != "" {
			ui.Text(c, txt).FontSize(12).Font(pal.mono).TextColor(t.Text).Selectable()
		}
	case "error":
		msg := out.EName + ": " + out.EValue
		if len(out.Traceback) > 0 {
			msg = strings.Join(out.Traceback, "\n")
		}
		ui.Text(c, msg).FontSize(12).Font(pal.mono).TextColor(t.Danger).Selectable()
	}
}
