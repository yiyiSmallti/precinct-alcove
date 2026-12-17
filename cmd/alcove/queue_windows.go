package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// The packaged alcove.exe is a window program: run from a terminal it has
// no output until it attaches to that terminal's console. Redirected
// output already works and is left alone.
func attachConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		if _, err := windows.GetFileType(h); err == nil {
			return
		}
	}
	const parent = ^uintptr(0) // ATTACH_PARENT_PROCESS
	if ok, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole").Call(parent); ok == 0 {
		return
	}
	if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout, os.Stderr = out, out
	}
}
