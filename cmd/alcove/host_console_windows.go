package main

import (
	"log"
	"os"

	"golang.org/x/sys/windows"
)

var procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

// earlier keeps the files os made at the start: collecting one would close the
// handle its successor uses.
var earlier []*os.File

// attachConsole lets `alcove --host …` talk to the terminal it was started
// in. mygo links the app for the GUI subsystem, so Windows gives it no
// console. Handles the caller redirected stay; the rest go to the parent's
// console. Without one (the service manager) nothing changes.
func attachConsole() {
	const parent = ^uintptr(0) // ATTACH_PARENT_PROCESS
	if ok, _, err := procAttachConsole.Call(parent); ok == 0 && err != windows.ERROR_ACCESS_DENIED {
		return // ERROR_ACCESS_DENIED: a console build, attached already
	}
	for _, std := range []struct {
		id   uint32
		name string
		mode uint32
		file **os.File
	}{
		{windows.STD_INPUT_HANDLE, "CONIN$", windows.FILE_SHARE_READ, &os.Stdin},
		{windows.STD_OUTPUT_HANDLE, "CONOUT$", windows.FILE_SHARE_WRITE, &os.Stdout},
		{windows.STD_ERROR_HANDLE, "CONOUT$", windows.FILE_SHARE_WRITE, &os.Stderr},
	} {
		earlier = append(earlier, *std.file)
		if h, err := windows.GetStdHandle(std.id); err == nil && h != 0 && h != windows.InvalidHandle {
			if kind, err := windows.GetFileType(h); err == nil && kind != windows.FILE_TYPE_UNKNOWN {
				// A file, a pipe, NUL or a console handle passed on.
				*std.file = os.NewFile(uintptr(h), (*std.file).Name())
				continue
			}
		}
		name, err := windows.UTF16PtrFromString(std.name)
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, std.mode, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		windows.SetStdHandle(std.id, h)
		*std.file = os.NewFile(uintptr(h), std.name)
	}
	// The logger took the standard error this process started with.
	log.SetOutput(os.Stderr)
}
