package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/appicon"
	"github.com/yiyiSmallti/precinct-alcove/internal/awake"
)

// background keeps Alcove running in the tray (Windows) or menu bar (macOS)
// once its window is closed (ADR 0017 第 1 期): closing hides the window, the
// tasks go on, and the menu says what runs and what waits, reopens the
// window, restarts into a downloaded update, or quits (SPEC 3.2 常驻).
type background struct {
	win      *mygo.Window
	on       atomic.Bool
	quitting atomic.Bool
	tray     *mygo.Tray
	// activity counts running tasks and what waits on the user; update is
	// the version downloaded and waiting for a restart, "" when none.
	activity func() (running, waiting int)
	update   func() string
	relaunch func()
	// keepAwake reports whether to keep the computer awake while tasks
	// run; awake holds that (ADR 0017 决定 6).
	keepAwake func() bool
	awake     awake.Keeper
	shown     string // the menu's status line as last set
	// presence is what the user chose for closing, the menu bar icon and the
	// app icon (apply).
	presence app.WindowPresence
	setIcon  func(png []byte) error
}

func newBackground(win *mygo.Window, activity func() (int, int), update func() string, relaunch func(), keepAwake func() bool) *background {
	b := &background{win: win, activity: activity, update: update, relaunch: relaunch, keepAwake: keepAwake, setIcon: mygo.App.Dock.SetIcon}
	win.OnClose(func(e *mygo.CloseEvent) {
		if !b.on.Load() || b.quitting.Load() {
			return
		}
		e.PreventDefault()
		if b.presence.CloseQuits {
			// Quitting asks first when tasks run or files are unsaved, and
			// the window stays when the user then says no.
			go mygo.App.Quit()
			return
		}
		win.Hide()
	})
	return b
}

// start keeps Alcove running behind its window for good, with its icon in
// the menu bar, and keeps the menu's status line current (UI thread).
func (b *background) start() {
	// Without an icon the Dock still brings the window back; elsewhere
	// nothing would, and closing must quit.
	if !b.syncTray() && runtime.GOOS != "darwin" {
		return
	}
	b.on.Store(true)
	go func() {
		for range time.Tick(3 * time.Second) {
			mygo.RunOnMain(b.refresh)
		}
	}()
}

// trayWanted reports whether the menu bar or the tray shows Alcove's icon:
// only the Mac, with its Dock, can do without.
func trayWanted(goos string, p app.WindowPresence) bool {
	return goos != "darwin" || !p.HideMenuBarIcon
}

// syncTray shows or removes the icon as the user chose, and reports whether
// it is as wanted.
func (b *background) syncTray() bool {
	want := trayWanted(runtime.GOOS, b.presence)
	switch {
	case want && b.tray == nil:
		t, err := mygo.NewTray(mygo.TrayOptions{ID: "alcove", Icon: trayIcon(), IconIsTemplate: true, ToolTip: "Alcove", Menu: b.menu("", "")})
		if err != nil {
			log.Printf("tray: %v", err)
			return false
		}
		b.tray, b.shown = t, ""
	case !want && b.tray != nil:
		b.tray.Destroy()
		b.tray = nil
	}
	return true
}

// apply is the shell's ApplyPresence hook (UI thread).
func (b *background) apply(p app.WindowPresence) {
	was := b.presence
	b.presence = p
	if p.HideMenuBarIcon != was.HideMenuBarIcon && b.on.Load() {
		b.syncTray()
	}
	if p.AppIcon != was.AppIcon {
		icon := appicon.PNG(p.AppIcon)
		if runtime.GOOS == "darwin" && (p.AppIcon == appicon.Default || !appicon.Known(p.AppIcon)) {
			icon = nil // the Dock's own, as the system draws it
		}
		if err := b.setIcon(icon); err != nil {
			log.Printf("app icon: %v", err)
		}
	}
}

// set is the shell's OnBackground hook (UI thread): a plugin that runs in
// the background used to be what kept Alcove in the menu bar; now it always
// stays there, so this only makes sure it does.
func (b *background) set(on bool) {
	if on && !b.on.Load() {
		b.start()
	}
}

// status is the menu's first line: what runs and what waits on the user.
func status(running, waiting int) string {
	switch {
	case running == 0 && waiting == 0:
		return "没有任务在跑"
	case waiting == 0:
		return fmt.Sprintf("%d 个任务在跑", running)
	case running == 0:
		return fmt.Sprintf("%d 件事等你", waiting)
	}
	return fmt.Sprintf("%d 个任务在跑 · %d 件事等你", running, waiting)
}

func (b *background) refresh() {
	running, waiting := b.activity()
	b.awake.Set(running > 0 && b.keepAwake())
	if b.tray == nil {
		return
	}
	line, v := status(running, waiting), b.update()
	if line+"\x00"+v == b.shown {
		return
	}
	b.shown = line + "\x00" + v
	b.tray.SetToolTip("Alcove · " + line)
	b.tray.SetMenu(b.menu(line, v))
}

func (b *background) menu(line, update string) *mygo.Menu {
	if line == "" {
		line = status(0, 0)
	}
	items := []*mygo.MenuItem{
		{Label: line, Disabled: true},
		{Type: mygo.MenuItemSeparator},
		{Label: "打开 Alcove", Click: func(*mygo.MenuItem, *mygo.Window) { b.show() }},
	}
	if update != "" {
		// Restarting asks first when tasks run, as any quit does (main.go).
		items = append(items, &mygo.MenuItem{Label: "立即更新到 " + update, Click: func(*mygo.MenuItem, *mygo.Window) { b.relaunch() }})
	}
	items = append(items, &mygo.MenuItem{Type: mygo.MenuItemSeparator},
		&mygo.MenuItem{Label: "退出 Alcove", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }})
	return mygo.NewMenu(items)
}

func (b *background) show() {
	b.win.Show()
	b.win.Focus()
}

// trayIcon draws Alcove's mark, the nook of its logo with a cushion on the
// floor, as a 36×36 black-on-transparent template image: the menu bar shows
// it 18pt high, so this is its 2x size. Edges are 4×4 supersampled.
func trayIcon() []byte {
	const n, ss = 36, 4
	nook := [][2]float64{{8.5, 28}, {8.5, 13.5}, {18, 8.5}, {27.5, 13.5}, {27.5, 28}}
	ink := func(x, y float64) bool {
		// The nook's wall: a 2.5-wide band inside the pentagon rounded by 4.
		if d := polyDist(x, y, nook) - 4; d <= 0 && d >= -2.5 {
			return true
		}
		// The cushion, a rounded rectangle resting on the floor.
		cx, cy := min(max(x, 14.6), 21.4), min(max(y, 25.1), 25.9)
		return math.Hypot(x-cx, y-cy) <= 3.6
	}
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			hit := 0
			for j := 0; j < ss; j++ {
				for i := 0; i < ss; i++ {
					if ink(float64(x)+(float64(i)+0.5)/ss, float64(y)+(float64(j)+0.5)/ss) {
						hit++
					}
				}
			}
			img.SetNRGBA(x, y, color.NRGBA{A: uint8(hit * 255 / (ss * ss))})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

// polyDist is the signed distance from (x, y) to a convex polygon given
// clockwise in image coordinates: negative inside.
func polyDist(x, y float64, poly [][2]float64) float64 {
	inside, d := true, math.Inf(1)
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		ex, ey, px, py := b[0]-a[0], b[1]-a[1], x-a[0], y-a[1]
		if ex*py-ey*px < 0 {
			inside = false
		}
		t := min(max((px*ex+py*ey)/(ex*ex+ey*ey), 0), 1)
		d = min(d, math.Hypot(px-t*ex, py-t*ey))
	}
	if inside {
		return -d
	}
	return d
}
