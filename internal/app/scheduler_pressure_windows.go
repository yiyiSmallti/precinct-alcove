package app

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var memoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func readHostPressure() (map[int][]int, bool) {
	var mem struct {
		Length, Load                                                               uint32
		Total, Available, PageTotal, PageAvailable, Virtual, FreeVirtual, Extended uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&mem)))
	low := ok != 0 && mem.Load >= 95
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, low
	}
	defer windows.CloseHandle(snapshot)
	children := map[int][]int{}
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snapshot, &p); err == nil; err = windows.Process32Next(snapshot, &p) {
		parent := int(p.ParentProcessID)
		children[parent] = append(children[parent], int(p.ProcessID))
	}
	return children, low
}
