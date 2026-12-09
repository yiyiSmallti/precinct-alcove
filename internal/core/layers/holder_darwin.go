package layers

import (
	"fmt"
	"math/big"
	"sync"

	"golang.org/x/sys/unix"
)

var bootOnce = sync.OnceValue(func() string {
	if s, err := unix.Sysctl("kern.bootsessionuuid"); err == nil {
		if h := hexBoot(s); h != "" {
			return h
		}
	}
	// LayerFS's fallback: kern.boottime as seconds * 10^6 + microseconds.
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return ""
	}
	n := new(big.Int).Mul(big.NewInt(tv.Sec), big.NewInt(1_000_000))
	n.Add(n, big.NewInt(int64(tv.Usec)))
	return fmt.Sprintf("%032x", n)
})

// thisBoot is this boot's id as LayerFS records it; "" when unreadable.
func thisBoot() string { return bootOnce() }

// pidNamespace: macOS has none; LayerFS records none there.
func pidNamespace() string { return "" }

// processStart is pid's start time in microseconds (proc_pidinfo's
// pbi_start, as LayerFS records it).
func processStart(pid int) (uint64, bool) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) {
		return 0, false
	}
	t := k.Proc.P_starttime
	return uint64(t.Sec)*1_000_000 + uint64(t.Usec), true
}
