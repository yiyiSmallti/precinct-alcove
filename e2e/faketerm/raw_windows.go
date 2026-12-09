package main

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// makeRaw puts the console in raw mode with virtual-terminal input, as the
// TUIs do on Windows; the func undoes it.
func makeRaw() func() {
	h := windows.Handle(windows.Stdin)
	var old uint32
	if windows.GetConsoleMode(h, &old) != nil {
		return func() {}
	}
	raw := old &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT)
	raw |= windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	windows.SetConsoleMode(h, raw)
	if out := windows.Handle(windows.Stdout); true {
		var m uint32
		if windows.GetConsoleMode(out, &m) == nil {
			windows.SetConsoleMode(out, m|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
		}
	}
	return func() { windows.SetConsoleMode(h, old) }
}

// shellCommand runs a hook's command line as the program would: through
// cmd.exe, the line as it is.
func shellCommand(cmd string) *exec.Cmd {
	c := exec.Command("cmd.exe")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: "/d /s /c \"" + cmd + "\""}
	return c
}

// detachTerminal lets go of the console (慢退出): its handles close.
func detachTerminal() {
	os.Stdin.Close()
	os.Stdout.Close()
	os.Stderr.Close()
}
