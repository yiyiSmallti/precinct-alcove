package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	dpiAware         = user32.NewProc("SetThreadDpiAwarenessContext")
	windowRect       = user32.NewProc("GetWindowRect")
	windowPID        = user32.NewProc("GetWindowThreadProcessId")
	foregroundWindow = user32.NewProc("GetForegroundWindow")
	windowAt         = user32.NewProc("WindowFromPoint")
	ancestor         = user32.NewProc("GetAncestor")
	cursorPos        = user32.NewProc("GetCursorPos")
	setCursorPos     = user32.NewProc("SetCursorPos")
	sendInput        = user32.NewProc("SendInput")
)

type windowsMouse struct {
	plan    dragPlan
	pid     uint32
	process windows.Handle
}

func (m windowsMouse) position() (dragPoint, error) {
	var pt dragPoint
	if ok, _, _ := cursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return pt, dragChanged
	}
	return pt, nil
}

func (m windowsMouse) move(pt dragPoint) error {
	if ok, _, _ := setCursorPos.Call(uintptr(pt.X), uintptr(pt.Y)); ok == 0 {
		return dragChanged
	}
	return nil
}

func (m windowsMouse) button(down bool) error {
	// INPUT with the MOUSEINPUT variant of the union.
	var input struct {
		Kind  uint32
		Mouse struct {
			X, Y              int32
			Data, Flags, Time uint32
			Extra             uintptr
		}
	}
	input.Mouse.Flags = 4 // MOUSEEVENTF_LEFTUP
	if down {
		input.Mouse.Flags = 2
	}
	if sent, _, _ := sendInput.Call(1, uintptr(unsafe.Pointer(&input)), unsafe.Sizeof(input)); sent != 1 {
		return errors.New("鼠标事件发送失败，请检查鼠标按键状态和权限级别")
	}
	return nil
}

func (m windowsMouse) check(pt dragPoint) error {
	if state, err := windows.WaitForSingleObject(m.process, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return dragChanged
	}
	h := uintptr(m.plan.WindowID)
	fg, _, _ := foregroundWindow.Call()
	b := m.plan.Bounds
	if ok, _, _ := windowRect.Call(h, uintptr(unsafe.Pointer(&b))); fg != h || ok == 0 || b != m.plan.Bounds ||
		pt.X < b.Left || pt.X >= b.Right || pt.Y < b.Top || pt.Y >= b.Bottom {
		return dragChanged
	}
	hit, _, _ := windowAt.Call(uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32)
	root, _, _ := ancestor.Call(hit, 2)
	if root != h {
		return dragChanged
	}
	for _, handle := range []uintptr{h, hit} {
		var pid uint32
		windowPID.Call(handle, uintptr(unsafe.Pointer(&pid)))
		if pid != m.pid {
			return dragChanged
		}
	}
	return nil
}

func finishDrag(ctx context.Context, target Application, r Result) (Result, error) {
	var plan dragPlan
	if json.Unmarshal(r.Data, &plan) != nil || plan.WindowID <= 0 || len(plan.Points) != 21 || unsafe.Sizeof(uintptr(0)) != 8 {
		return Result{}, dragChanged
	}
	pid := uint32(target.PID)
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return Result{}, dragChanged
	}
	defer windows.CloseHandle(handle)
	var start, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(handle, &start, &exit, &kernel, &user) != nil {
		return Result{}, dragChanged
	}
	// .NET DateTime ticks begin in 0001, FILETIME in 1601.
	ticks := uint64(start.HighDateTime)<<32 | uint64(start.LowDateTime)
	if strconv.FormatUint(ticks+504911232000000000, 10) != target.Start {
		return Result{}, dragChanged
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if dpiAware.Find() == nil {
		prev, _, _ := dpiAware.Call(^uintptr(3))
		if prev == 0 {
			return Result{}, dragChanged
		}
		defer dpiAware.Call(prev)
	}
	if err := performDrag(ctx, windowsMouse{plan, pid, handle}, plan.Points); err != nil {
		return Result{}, err
	}
	r.Data, _ = json.Marshal(map[string]any{"windowId": plan.WindowID, "sent": true})
	return r, nil
}
