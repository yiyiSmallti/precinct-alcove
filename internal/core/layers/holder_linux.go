package layers

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

var bootOnce = sync.OnceValue(func() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return hexBoot(string(b))
})

// thisBoot is this boot's id as LayerFS records it; "" when unreadable.
func thisBoot() string { return bootOnce() }

// pidNamespace is this process's PID namespace inode, as LayerFS records
// it after "ns:"; "" when unreadable.
func pidNamespace() string {
	t, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return ""
	}
	t = strings.TrimSuffix(strings.TrimPrefix(t, "pid:["), "]")
	if _, err := strconv.ParseUint(t, 10, 64); err != nil {
		return ""
	}
	return t
}

// processStart is pid's start time in clock ticks since boot (field 22 of
// /proc/<pid>/stat, as LayerFS records it).
func processStart(pid int) (uint64, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// The command name may hold spaces and parentheses: count fields
	// after its last ")".
	i := strings.LastIndex(string(b), ")")
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b)[i+1:])
	if len(f) < 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(f[19], 10, 64)
	return n, err == nil
}
