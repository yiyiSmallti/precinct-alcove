package shell

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const tabEmulator tabKind = "emulator"

type emulatorPane struct {
	ctx                   context.Context
	cancel, stop          context.CancelFunc
	platform              emulator.Platform
	want                  string // the device to connect to once they are listed
	devices               []emulator.Device
	device                emulator.Device
	busy, notice, problem string
	picture               *ui.Bitmap
	next                  *emulator.Frame // arrived since the last redraw
	rotation              int
	source                string
	paused, logs, install bool
	text, path, lines     string
	clipboard             *string
	press                 emulator.Point
	release               func() // lets go of the device's helper process
	pressed               time.Time
}

// Only the panes drawn in this frame can keep capturing. This also covers
// task changes, folding the column, and switching to another page. Split
// groups can draw several at once, and a frame says nothing about the panes
// other windows draw.
func (s *Shell) emulatorFrame() func() {
	var previous []*emulatorPane
	for p, owner := range s.emulators {
		if owner == s.deskFrame {
			previous = append(previous, p)
			delete(s.emulators, p)
		}
	}
	return func() {
		for _, p := range previous {
			if _, drawn := s.emulators[p]; !drawn {
				p.detach()
			}
		}
	}
}

// closeEmulators stops the panes of a window that is going away.
func (s *Shell) closeEmulators(w *deskWindow) {
	for p, owner := range s.emulators {
		if owner == w {
			delete(s.emulators, p)
			p.detach()
		}
	}
}

// emulatorShotHome reports whether the message box a screenshot was taken
// for is still there. Split groups and other windows show tasks that are not
// the workspace's current one.
func emulatorShotHome(v *wsView, tk *taskView) bool {
	if tk != nil {
		return v.tasks[tk.meta.ID] == tk
	}
	return v.desk.layout != nil || v.tasks[v.current] == nil
}

func (p *emulatorPane) detach() {
	if p == nil {
		return
	}
	p.stopVideo()
	if p.cancel != nil {
		p.cancel()
	}
	p.letGo()
	p.ctx, p.cancel, p.clipboard = nil, nil, nil
	p.busy, p.lines, p.text, p.path = "", "", "", ""
	p.logs, p.install = false, false
}

func (p *emulatorPane) letGo() {
	if p.release != nil {
		p.release()
		p.release = nil
	}
}

func (p *emulatorPane) stopVideo() {
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
	p.picture, p.next, p.source, p.pressed = nil, nil, "", time.Time{}
}

// Apply results only to the same pane lifetime. An old screenshot must
// never reach another task or write its clipboard.
func (p *emulatorPane) work(s *Shell, label string, fn func(context.Context) error, done func()) {
	if p.busy != "" || p.ctx == nil {
		return
	}
	ctx := p.ctx
	p.busy, p.notice, p.problem = label, "", ""
	go func() {
		err := fn(ctx)
		s.post(func() {
			if ctx.Err() != nil {
				return
			}
			p.busy = ""
			if err != nil {
				p.problem = describe(err)
				return
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (p *emulatorPane) refresh(s *Shell) {
	p.stopVideo()
	p.letGo()
	p.devices, p.device, p.paused = nil, emulator.Device{}, false
	p.logs, p.install, p.text, p.path, p.lines = false, false, "", "", ""
	platform := p.platform
	var devices []emulator.Device
	var warning error
	p.work(s, tx("正在查找设备…"), func(ctx context.Context) error {
		devices, warning = emulator.List(ctx, platform)
		return nil
	}, func() {
		p.devices = devices
		if warning != nil {
			p.problem = describe(warning)
		}
		p.connectWanted(s)
	})
}

func (p *emulatorPane) connect(s *Shell, d emulator.Device) {
	var live emulator.Device
	p.work(s, fmt.Sprintf(tx("正在连接 %s…"), d.Name), func(ctx context.Context) error {
		var err error
		live, err = d.Boot(ctx)
		return err
	}, func() { p.device = live; p.devices = nil; p.paused = false })
}

func (p *emulatorPane) video(s *Shell) {
	if p.stop != nil || p.paused || !p.device.Ready() {
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.stop = cancel
	d := p.device
	go func() {
		// One pending frame at most, even when the window is blocked by a dialog.
		ready := make(chan struct{}, 1)
		err := d.Stream(ctx, func(f emulator.Frame) {
			select {
			case ready <- struct{}{}:
			default:
				return
			}
			// Update takes these pixels as they are, off the UI thread's time.
			pixels := image.NewRGBA(image.Rectangle{Max: f.Bounds().Size()})
			draw.Draw(pixels, pixels.Bounds(), f.Image, f.Bounds().Min, draw.Src)
			s.post(func() {
				defer func() { <-ready }()
				if ctx.Err() == nil {
					p.next = &emulator.Frame{Image: pixels, Source: f.Source, Rotation: f.Rotation}
				}
			})
		})
		s.post(func() {
			if ctx.Err() == nil {
				p.stopVideo()
				p.paused = true
				if err != nil {
					p.problem = describe(err)
				}
			}
		})
	}()
}

// showNext puts the newest frame on screen. It runs in the view, as
// Bitmap.Update asks. The video keeps one bitmap: each new one would hold a
// texture of its own on the GPU for hundreds of frames.
func (p *emulatorPane) showNext() {
	f := p.next
	if f == nil {
		return
	}
	p.next = nil
	if p.picture == nil {
		p.picture = ui.NewBitmap(f.Image)
	} else {
		p.picture.Update(f.Image)
	}
	p.source, p.rotation = f.Source, f.Rotation
}

// emulatorHere reports whether the page's tasks run on this computer, where
// the devices are: in this process or on its resident host.
func (s *Shell) emulatorHere() bool { return !s.isRemote() || s.showsHost() }

func (s *Shell) emulatorPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	if !s.emulatorHere() {
		ui.Text(c, tx("请在本机任务中连接模拟器")).TextColor(pal.subtle)
		return
	}
	if st.emulator == nil {
		st.emulator = s.newEmulatorPane()
	}
	p := st.emulator
	if s.emulators == nil {
		s.emulators = map[*emulatorPane]*deskWindow{}
	}
	s.emulators[p] = s.deskFrame
	if p.ctx == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
		if !p.device.Ready() {
			p.refresh(s)
		}
	}
	if p.release == nil && p.device.Ready() {
		p.release = emulator.Hold(p.device)
	}
	if p.clipboard != nil {
		c.WriteClipboard(*p.clipboard)
		p.clipboard = nil
		p.notice = tx("已复制设备剪贴板文字")
	}
	ui.Column(c).Grow(1).MinHeight(0).Padding(8).Gap(8).Clip().Children(func() {
		if p.device.Ready() {
			p.controls(c, pal, s, v, tk)
		} else {
			p.inventory(c, pal, s)
		}
		msg, color := p.notice, pal.subtle
		if p.busy != "" {
			msg = p.busy
		}
		if p.problem != "" {
			msg, color = p.problem, c.Theme().Danger
		}
		if msg != "" {
			ui.Text(c, msg).FontSize(12).TextColor(color).SingleLine().Ellipsis("…").Tooltip(msg).Shrink(0)
		}
	})
}

func (p *emulatorPane) inventory(c *ui.Context, pal *palette, s *Shell) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, platform := range []emulator.Platform{emulator.IOS, emulator.Android} {
			if platform == emulator.IOS && runtime.GOOS != "darwin" {
				continue
			}
			chip := chipButton(c, pal, string(platform), string(platform), p.platform == platform).Disabled(p.busy != "")
			chip.Children(func() { ui.Text(c, string(platform)).FontSize(12) })
			if chip.Clicked() && p.platform != platform {
				p.platform, p.want = platform, ""
				p.refresh(s)
			}
		}
		ui.Spacer(c)
		if smallUsableButton(c, btnSecondary, tx("刷新"), p.busy == "").Clicked() {
			p.refresh(s)
		}
	})
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			hint := tx("请开启 USB 调试并允许此电脑连接。安装 FFmpeg 可使用视频流，剪贴板和中文输入需要 scrcpy。")
			if p.platform == emulator.IOS {
				hint = tx("使用 Xcode 管理设备。点击、滑动、输入和旋转需要安装 serve-sim。")
			}
			ui.Text(c, hint).FontSize(12).TextColor(pal.subtle)
			if len(p.devices) == 0 && p.busy == "" {
				msg := tx("没有可用设备")
				if p.problem != "" {
					msg = p.problem
				}
				ui.Text(c, msg).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
			}
			for _, d := range p.devices {
				ui.Row(c).Key(d.ID).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, d.Name).FontSize(13).SingleLine().Ellipsis("…").Tooltip(d.ID)
						detail := d.ID
						if d.Platform == emulator.IOS {
							detail = "iOS " + d.Runtime
						}
						if !d.Ready() && !d.CanBoot() {
							detail += " · " + map[string]string{"offline": tx("离线"), "unauthorized": tx("待授权"), "Booting": tx("正在启动"), "no": tx("无权限")}[d.State]
						}
						ui.Text(c, detail).SingleLine().Ellipsis("…").FontSize(12).TextColor(pal.subtle)
					})
					label := tx("连接")
					if d.CanBoot() {
						label = tx("启动")
					} else if !d.Ready() {
						label = tx("不可用")
					}
					if smallUsableButton(c, btnSecondary, label, p.busy == "" && (d.Ready() || d.CanBoot())).Clicked() {
						p.connect(s, d)
					}
				})
			}
		})
	})
}

func (p *emulatorPane) controls(c *ui.Context, pal *palette, s *Shell, v *wsView, tk *taskView) {
	d := p.device
	free := p.busy == ""
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		if smallUsableButton(c, btnGhost, tx("切换设备"), free).Clicked() {
			p.refresh(s)
			return
		}
		ui.Text(c, d.Name).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(d.ID)
		smallUsableButton(c, btnSecondary, tx("更多"), free).PopoverMenuButton(func(m *ui.Menu) { p.menu(c, m, s) })
	})
	if !p.device.Ready() {
		return
	}
	if p.install {
		p.packageForm(c, pal, s)
		return
	}
	if p.logs {
		ui.Row(c).Gap(4).Children(func() {
			if smallUsableButton(c, btnSecondary, tx("返回画面"), free).Clicked() {
				p.logs = false
				p.lines = ""
			}
			if smallUsableButton(c, btnGhost, tx("刷新日志"), free).Clicked() {
				p.loadLogs(s)
			}
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() { ui.Text(c, p.lines).FontSize(12).Selectable() })
		return
	}
	p.video(s)
	p.showNext()
	ui.Row(c).Gap(4).Wrap().Children(func() {
		if smallUsableButton(c, btnSecondary, tx("旋转"), free && p.picture != nil).Clicked() {
			w, h := p.picture.Size()
			if p.rotation%180 != 0 {
				w, h = h, w
			}
			p.work(s, tx("正在旋转…"), func(ctx context.Context) error { return d.Rotate(ctx, h >= w) }, p.stopVideo)
		}
		if smallUsableButton(c, btnSecondary, tx("日志"), free).Clicked() {
			p.stopVideo()
			p.logs = true
			p.loadLogs(s)
		}
		if smallUsableButton(c, btnSecondary, tx("装包"), free).Clicked() {
			p.stopVideo()
			p.install = true
		}
		blocked := s.emulatorShotBlocked(tk)
		shot := smallUsableButton(c, btnSecondary, tx("截图加入对话"), free && blocked == "")
		if blocked != "" {
			shot.Tooltip(blocked)
		}
		if shot.Clicked() {
			var png []byte
			device := s.remote.activeID
			p.work(s, tx("正在截图…"), func(ctx context.Context) error {
				var err error
				png, err = d.Screenshot(ctx)
				return err
			}, func() {
				if !emulatorShotHome(v, tk) || s.remote.activeID != device {
					return
				}
				if err := s.attachEmulatorShot(v, tk, png); err != nil {
					p.problem = describe(err)
				} else {
					p.notice = tx("截图已加入输入框")
					if tk != nil && (tk.hostScreenOn || tk.term != nil && termView(tk) == viewTerminal) {
						p.notice = tx("截图已加入输入框，切到「客户端」后发送")
					}
				}
			})
		}
	})
	if p.paused {
		if smallButton(c, btnSecondary, tx("重新连接画面")).Clicked() {
			p.paused = false
			p.problem = ""
		}
		ui.Spacer(c)
	} else if p.picture == nil {
		ui.Spacer(c)
		ui.Text(c, tx("正在读取画面…")).FontSize(12).TextColor(pal.subtle)
		ui.Spacer(c)
	} else {
		p.screen(c, s)
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		field := textField(c, pal, &p.text, btnS, free).Grow(1).MinWidth(0).Placeholder(tx("向设备输入文字")).Label(tx("设备文字"))
		if (smallUsableButton(c, btnSecondary, tx("输入"), free && p.text != "").Clicked() || field.Submitted()) && p.text != "" {
			value := p.text
			p.work(s, tx("正在输入…"), func(ctx context.Context) error { return d.Type(ctx, value) }, func() { p.text = "" })
		}
	})
}

// emulatorShotBlocked says why tk's page has no message box to put a
// picture in, or "".
func (s *Shell) emulatorShotBlocked(tk *taskView) string {
	switch {
	case s.App == nil || !s.emulatorHere():
		return tx("这里不能添加附件")
	case tk == nil:
		return ""
	case tk.meta.HandedTo != "":
		return tx("这个任务已经切换给别的 Agent，不再接收输入")
	case tk.isTerminal() && (!termsess.Rich(tk.meta.Terminal.Program) || tk.term != nil && (tk.term.missing || tk.term.unreadable != "")):
		return tx("这个终端会话没有对话输入框，可以用「更多 → 保存截图」")
	}
	return ""
}

func (s *Shell) attachEmulatorShot(v *wsView, tk *taskView, png []byte) error {
	// The session can have changed while the device took the picture.
	if why := s.emulatorShotBlocked(tk); why != "" {
		return errors.New(why)
	}
	path, err := s.stageImage(png)
	if err != nil {
		return err
	}
	if tk != nil && tk.term != nil {
		s.attachImage(tk, path)
		return nil
	}
	input := &v.draft
	if tk != nil {
		input = &tk.input
	}
	composerAttach[input] = append(composerAttach[input], path)
	return nil
}

func (p *emulatorPane) loadLogs(s *Shell) {
	d := p.device
	var lines string
	p.work(s, tx("正在读取日志…"), func(ctx context.Context) error {
		var err error
		lines, err = d.Logs(ctx, 200)
		return err
	}, func() {
		if lines == "" {
			lines = tx("暂无日志")
		}
		p.lines = lines
	})
}

// writeScreenshot writes to the path the save dialog returned. The dialog
// asked before replacing that file, but not one the added suffix leads to.
func writeScreenshot(path string, png []byte) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		path += ".png"
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(png)
	return errors.Join(err, f.Close())
}

func (p *emulatorPane) menu(c *ui.Context, m *ui.Menu, s *Shell) {
	d := p.device
	if s.SaveImage != nil && m.Item(tx("保存截图…")).Chosen() {
		save, saved := s.SaveImage, true
		p.work(s, tx("正在保存截图…"), func(ctx context.Context) error {
			data, err := d.Screenshot(ctx)
			if err != nil {
				return err
			}
			path, err := save("模拟器-" + time.Now().Format("20060102-150405") + ".png")
			if err != nil || path == "" {
				saved = false
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return writeScreenshot(path, data)
		}, func() {
			if saved {
				p.notice = tx("截图已保存")
			}
		})
	}
	if m.Item(tx("主屏幕")).Chosen() {
		p.work(s, tx("正在返回主屏幕…"), func(ctx context.Context) error { return d.Button(ctx, "home") }, nil)
	}
	if d.Platform != emulator.Android {
		return
	}
	if m.Item(tx("返回上一级")).Chosen() {
		p.work(s, tx("正在返回…"), func(ctx context.Context) error { return d.Button(ctx, "back") }, nil)
	}
	if m.Item(tx("恢复自动旋转")).Chosen() {
		p.work(s, tx("正在恢复旋转…"), d.AutoRotate, p.stopVideo)
	}
	m.Separator()
	if m.Item(tx("复制设备剪贴板到本机")).Chosen() {
		var value string
		p.work(s, tx("正在读取剪贴板…"), func(ctx context.Context) error {
			var err error
			value, err = d.ReadClipboard(ctx)
			return err
		}, func() { p.clipboard = &value })
	}
	if m.Item(tx("复制本机文字到设备剪贴板")).Chosen() {
		value := c.ReadClipboard()
		if value == "" {
			p.problem = tx("本机剪贴板没有文字")
			return
		}
		p.work(s, tx("正在写入剪贴板…"), func(ctx context.Context) error { return d.WriteClipboard(ctx, value) }, func() { p.notice = tx("已复制到设备剪贴板") })
	}
}

func (p *emulatorPane) packageForm(c *ui.Context, pal *palette, s *Shell) {
	d := p.device
	ext := ".apk"
	if d.Platform == emulator.IOS {
		ext = ".app"
	}
	ui.Text(c, fmt.Sprintf(tx("安装到 %s（%s）"), d.Name, d.ID)).FontSize(13)
	ui.Text(c, fmt.Sprintf(tx("请选择可信的 %s 安装包。安装可能替换设备上的同名应用。"), ext)).FontSize(12).TextColor(pal.subtle)
	free := p.busy == ""
	textField(c, pal, &p.path, btnM, free).Placeholder(fmt.Sprintf(tx("%s 完整路径"), ext)).Label(tx("安装包路径"))
	ui.Row(c).Gap(4).Wrap().Children(func() {
		if files := s.PickFiles; files != nil && smallUsableButton(c, btnSecondary, tx("选择文件…"), free).Clicked() {
			var paths []string
			p.work(s, tx("正在选择文件…"), func(context.Context) error {
				var err error
				paths, err = files()
				return err
			}, func() {
				if len(paths) > 0 {
					p.path = paths[0]
				}
			})
		}
		if smallUsableButton(c, btnGhost, tx("取消"), free).Clicked() {
			p.install = false
			p.path = ""
			p.problem = ""
		}
		if smallUsableButton(c, btnPrimary, tx("确认安装"), free && strings.TrimSpace(p.path) != "").Clicked() {
			path := strings.TrimSpace(p.path)
			p.work(s, tx("正在安装…"), func(ctx context.Context) error { return d.Install(ctx, path) }, func() { p.notice = tx("安装完成"); p.install = false; p.path = "" })
		}
	})
	ui.Spacer(c)
}

// screenPoint inverts the same centered Contain fit used by the painter.
// A press in the letterbox is never sent to the device.
func screenPoint(x, y, w, h float32, size image.Point) (emulator.Point, bool) {
	if w <= 0 || h <= 0 || size.X <= 0 || size.Y <= 0 {
		return emulator.Point{}, false
	}
	scale := min(w/float32(size.X), h/float32(size.Y))
	width, height := float32(size.X)*scale, float32(size.Y)*scale
	u, v := (x-(w-width)/2)/width, (y-(h-height)/2)/height
	return emulator.Point{X: float64(max(0, min(u, 1))), Y: float64(max(0, min(v, 1)))}, u >= 0 && u <= 1 && v >= 0 && v <= 1
}

func (p *emulatorPane) screen(c *ui.Context, s *Shell) {
	picture, d := p.picture, p.device
	size := image.Pt(picture.Size())
	rotation := p.rotation
	if rotation%180 != 0 {
		size.X, size.Y = size.Y, size.X
	}
	box := ui.Box(c).Key("emulator-screen").Grow(1).MinHeight(0).Clip().Label(tx("设备画面")).Cursor(ui.CursorPointer)
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		if rotation%180 != 0 {
			r = ui.Rect{X: cx - r.H/2, Y: cy - r.W/2, W: r.H, H: r.W}
		}
		painter.Transform(ui.Rotation(float32(rotation)), cx, cy, func() { painter.Image(picture, r, ui.Contain) })
	})
	x, y, _ := box.PointerPosition()
	r := box.LayoutBounds()
	point, inside := screenPoint(x, y, r.W, r.H, size)
	point = emulator.RawPoint(point, rotation)
	_, _, ended := box.DragEnded()
	clicked, held := box.Clicked(), box.Pressed()
	if p.busy != "" {
		p.pressed = time.Time{}
		return
	}
	if held && p.pressed.IsZero() && inside {
		p.pressed, p.press = time.Now(), point
	}
	if ended || clicked {
		start, at := p.press, p.pressed
		p.pressed = time.Time{}
		switch {
		case ended && !at.IsZero():
			duration := min(2*time.Second, max(80*time.Millisecond, time.Since(at)))
			p.work(s, tx("滑动中…"), func(ctx context.Context) error { return d.Swipe(ctx, start, point, size, duration) }, nil)
		case clicked && inside:
			p.work(s, tx("点击中…"), func(ctx context.Context) error { return d.Tap(ctx, point, size) }, nil)
		}
	} else if !held && !box.Dragging() {
		p.pressed = time.Time{}
	}
	ui.Text(c, fmt.Sprintf(tx("%s · 点击或拖动画面操作"), p.source)).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
}
