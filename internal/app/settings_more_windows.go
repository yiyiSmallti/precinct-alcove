package app

import "golang.org/x/sys/windows"

func diskSpace(dir string) (free, total uint64) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil || windows.GetDiskFreeSpaceEx(p, &free, &total, nil) != nil {
		return 0, 0
	}
	return free, total
}
