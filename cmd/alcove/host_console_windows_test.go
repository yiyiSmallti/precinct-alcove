package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The installed app is linked for the GUI subsystem. Run from a console, its
// --host commands still print there, and alcove-host.cmd waits for them and
// passes their exit code on.
func TestHostConsoleOutput(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Alcove.exe")
	if out, err := exec.Command("go", "build", "-ldflags", "-H=windowsgui", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "resources", "windows", "alcove-host.cmd"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := filepath.Join(dir, "alcove-host.cmd")
	if err = os.WriteFile(cmd, script, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALCOVE_DATA_DIR", filepath.Join(dir, "data"))
	if out, code := runInConsole(t, `cmd.exe /d /c "`+cmd+`" help`); code != 0 || !strings.Contains(out, "service install") || !strings.Contains(out, "用法") {
		t.Fatalf("help: %d %q", code, out)
	}
	if out, code := runInConsole(t, `cmd.exe /d /c "`+cmd+`" stop`); code != 1 || !strings.Contains(out, "--yes") {
		t.Fatalf("stop: %d %q", code, out)
	}
	// Redirected output goes where the caller sent it.
	if out, err := exec.Command(cmd, "help").Output(); err != nil || !bytes.Contains(out, []byte("service install")) {
		t.Fatalf("redirected: %v %q", err, out)
	}
	if out, err := exec.Command(cmd, "stop").CombinedOutput(); err == nil || !bytes.Contains(out, []byte("--yes")) {
		t.Fatalf("redirected error: %v %q", err, out)
	}
	// From a prompt: output into a file, errors still on the screen.
	file := filepath.Join(dir, "out.txt")
	if out, code := runInConsole(t, `cmd.exe /d /c ""`+cmd+`" help > "`+file+`""`); code != 0 || strings.Contains(out, "service install") {
		t.Fatalf("into a file: %d %q", code, out)
	}
	if b, err := os.ReadFile(file); err != nil || !bytes.Contains(b, []byte("service install")) {
		t.Fatalf("into a file: %v %q", err, b)
	}
	if out, code := runInConsole(t, `cmd.exe /d /c ""`+cmd+`" stop > "`+file+`""`); code != 1 || !strings.Contains(out, "--yes") {
		t.Fatalf("error beside a file: %d %q", code, out)
	}
}

// runInConsole runs a command line in a pseudo-console of its own.
func runInConsole(t *testing.T, line string) (string, uint32) {
	t.Helper()
	var inR, inW, outR, outW, console windows.Handle
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(windows.CreatePipe(&inR, &inW, nil, 0))
	check(windows.CreatePipe(&outR, &outW, nil, 0))
	check(windows.CreatePseudoConsole(windows.Coord{X: 200, Y: 60}, inR, outW, 0, &console))
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	defer windows.CloseHandle(inW)
	attrs, err := windows.NewProcThreadAttributeList(1)
	check(err)
	defer attrs.Delete()
	check(attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)))
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Without this the child gets this test's own redirected handles.
	si.Flags = windows.STARTF_USESTDHANDLES
	text, err := windows.UTF16PtrFromString(line)
	check(err)
	var pi windows.ProcessInformation
	check(windows.CreateProcess(nil, text, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi))
	defer windows.CloseHandle(pi.Process)
	windows.CloseHandle(pi.Thread)
	read := make(chan string, 1)
	out := os.NewFile(uintptr(outR), "console")
	go func() { b, _ := io.ReadAll(out); read <- string(b) }()
	if ev, err := windows.WaitForSingleObject(pi.Process, 60_000); err != nil || ev != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(pi.Process, 1)
		windows.ClosePseudoConsole(console)
		t.Fatal("still running", ev, err)
	}
	var code uint32
	check(windows.GetExitCodeProcess(pi.Process, &code))
	time.Sleep(500 * time.Millisecond) // the console draws on its own time
	windows.ClosePseudoConsole(console)
	return <-read, code
}
