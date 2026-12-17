package main

import (
	"log"
	"os"

	"golang.org/x/sys/windows"
)

var procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

// earlier keeps the files os made at the start: collecting one would close its
// handle, whose number another may use by then.
var earlier []*os.File

// openHandle is the process's standard handle, 0 when there is none behind it.
func openHandle(id uint32) windows.Handle {
	h, err := windows.GetStdHandle(id)
	if err != nil || h == 0 || h == windows.InvalidHandle {
		return 0
	}
	if kind, err := windows.GetFileType(h); err != nil || kind == windows.FILE_TYPE_UNKNOWN {
		return 0
	}
	return h
}

// attachConsole lets `alcove --host …` talk to the terminal it was started
// in. mygo links the app for the GUI subsystem, so Windows gives it no
// console. Handles the caller redirected stay; the rest go to the parent's
// console. Without one (the service manager) nothing changes.
func attachConsole() {
	// Attaching puts the console's handles in place of all three, unless the
	// caller passed its own with STARTF_USESTDHANDLES, which cmd.exe does not
	// for a redirection: take them before.
	ids := []uint32{windows.STD_INPUT_HANDLE, windows.STD_OUTPUT_HANDLE, windows.STD_ERROR_HANDLE}
	passed := make([]windows.Handle, len(ids))
	for i, id := range ids {
		passed[i] = openHandle(id)
	}
	const parent = ^uintptr(0) // ATTACH_PARENT_PROCESS
	if ok, _, err := procAttachConsole.Call(parent); ok == 0 && err != windows.ERROR_ACCESS_DENIED {
		return // ERROR_ACCESS_DENIED: a console build, attached already
	}
	for i, std := range []struct {
		name string
		mode uint32
		file **os.File
	}{
		{"CONIN$", windows.FILE_SHARE_READ, &os.Stdin},
		{"CONOUT$", windows.FILE_SHARE_WRITE, &os.Stdout},
		{"CONOUT$", windows.FILE_SHARE_WRITE, &os.Stderr},
	} {
		var mode uint32
		if h := passed[i]; h != 0 && windows.GetConsoleMode(h, &mode) != nil {
			// A file, a pipe or NUL: *std.file has it since the start.
			windows.SetStdHandle(ids[i], h)
			continue
		}
		earlier = append(earlier, *std.file)
		if h := openHandle(ids[i]); h != 0 {
			*std.file = os.NewFile(uintptr(h), (*std.file).Name())
			continue
		}
		name, err := windows.UTF16PtrFromString(std.name)
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, std.mode, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		windows.SetStdHandle(ids[i], h)
		*std.file = os.NewFile(uintptr(h), std.name)
	}
	// The logger took the standard error this process started with.
	log.SetOutput(os.Stderr)
}
