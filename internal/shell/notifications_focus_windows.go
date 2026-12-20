//go:build windows

package shell

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procNtQueryWnfStateData = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryWnfStateData")

// systemFocusSilences reports whether 专注助手 (请勿打扰) is on: the shell
// publishes its profile as a state that no documented API reads. Not
// finding it out plays the sound.
func systemFocusSilences() bool {
	if procNtQueryWnfStateData.Find() != nil {
		return false
	}
	activeProfile := uint64(0x0D83063EA3BF1C75)
	var stamp, profile uint32
	size := uint32(unsafe.Sizeof(profile))
	status, _, _ := procNtQueryWnfStateData.Call(uintptr(unsafe.Pointer(&activeProfile)), 0, 0,
		uintptr(unsafe.Pointer(&stamp)), uintptr(unsafe.Pointer(&profile)), uintptr(unsafe.Pointer(&size)))
	// 1 is priority only, 2 alarms only.
	return int32(status) >= 0 && size == uint32(unsafe.Sizeof(profile)) && (profile == 1 || profile == 2)
}
