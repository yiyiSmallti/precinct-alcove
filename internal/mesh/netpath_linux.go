package mesh

import (
	"bufio"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// defaultRouteIndexes lists the interfaces with an IPv4 default route,
// lowest metric first (/proc/net/route).
func defaultRouteIndexes() []int {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil
	}
	defer f.Close()
	type r struct {
		idx, metric int
	}
	var rs []r
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 8 || fs[1] != "00000000" || fs[7] != "00000000" {
			continue
		}
		i, err := net.InterfaceByName(fs[0])
		if err != nil {
			continue
		}
		m, _ := strconv.Atoi(fs[6])
		rs = append(rs, r{i.Index, m})
	}
	sort.SliceStable(rs, func(a, b int) bool { return rs[a].metric < rs[b].metric })
	out := make([]int, len(rs))
	for i, x := range rs {
		out[i] = x.idx
	}
	return out
}

// bindToInterface scopes a socket to one interface (SO_BINDTODEVICE).
// Without CAP_NET_RAW (kernels before 5.7) this fails and the socket is
// opened unbound instead.
func bindToInterface(fd uintptr, _ string, _ int, name string) error {
	return unix.BindToDevice(int(fd), name)
}
