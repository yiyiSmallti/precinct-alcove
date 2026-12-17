//go:build windows

package ports

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// maxEnvironment bounds how much of a process's environment is read.
const maxEnvironment = 1 << 20

// windowsProcessContext reads a process's working directory and the terminal
// session named in its environment from the process itself: netstat and the
// process table tell neither. Both are "" for a process this user may not
// read.
func windowsProcessContext(pid int) (cwd, session string) {
	if pid <= 4 { // the idle and system processes
		return "", ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return "", ""
	}
	defer windows.CloseHandle(h)
	var info windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil) != nil || info.PebBaseAddress == nil {
		return "", ""
	}
	var peb windows.PEB
	read := func(at uintptr, into unsafe.Pointer, size uintptr) bool {
		var n uintptr
		return at != 0 && windows.ReadProcessMemory(h, at, (*byte)(into), size, &n) == nil && n == size
	}
	// Up to the parameters' address: what follows is not needed.
	if !read(uintptr(unsafe.Pointer(info.PebBaseAddress)), unsafe.Pointer(&peb), unsafe.Offsetof(peb.ProcessParameters)+unsafe.Sizeof(peb.ProcessParameters)) {
		return "", ""
	}
	var params windows.RTL_USER_PROCESS_PARAMETERS
	if !read(uintptr(unsafe.Pointer(peb.ProcessParameters)), unsafe.Pointer(&params), unsafe.Offsetof(params.EnvironmentVersion)) {
		return "", ""
	}
	if n := params.CurrentDirectory.DosPath.Length / 2; n > 0 {
		buf := make([]uint16, n)
		if read(uintptr(unsafe.Pointer(params.CurrentDirectory.DosPath.Buffer)), unsafe.Pointer(&buf[0]), uintptr(n)*2) {
			cwd = windows.UTF16ToString(buf)
		}
	}
	if n := min(params.EnvironmentSize, maxEnvironment) / 2; n > 0 {
		buf := make([]uint16, n)
		if read(uintptr(params.Environment), unsafe.Pointer(&buf[0]), n*2) {
			session = sessionFromEnvironment(buf)
		}
	}
	return cwd, session
}
