package runtime

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ChildActivity includes grandchildren and notices short-lived process
// replacements as well as CPU progress in a long-running command.
func ChildActivity(leaders []int) map[int]string {
	out := make(map[int]string, len(leaders))
	if len(leaders) == 0 {
		return out
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)
	parents := map[uint32]uint32{}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var pids []uint32
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		parents[entry.ProcessID] = entry.ParentProcessID
		pids = append(pids, entry.ProcessID)
	}
	for _, pid := range leaders {
		out[pid] = ""
	}
	for _, pid := range pids {
		for parent, depth := parents[pid], 0; parent != 0 && depth < len(parents); parent, depth = parents[parent], depth+1 {
			if _, ok := out[int(parent)]; !ok {
				continue
			}
			var created, exited, kernel, user windows.Filetime
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
				windows.GetProcessTimes(h, &created, &exited, &kernel, &user)
				windows.CloseHandle(h)
			}
			out[int(parent)] += fmt.Sprintf("%d:%v:%v;", pid, kernel, user)
			break
		}
	}
	return out
}

// All descendants, including new process groups, belong to the same job.
func collectDetached(int) func() { return func() {} }
