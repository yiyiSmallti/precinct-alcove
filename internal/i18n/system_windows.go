package i18n

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func nativeLanguage() string {
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	id, _, _ := kernel.NewProc("GetUserDefaultUILanguage").Call()
	var name [85]uint16
	n, _, _ := kernel.NewProc("LCIDToLocaleName").Call(id, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), 0)
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(name[:])
}
