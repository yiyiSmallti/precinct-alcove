//go:build !darwin && !windows

package app

import (
	"os"
	"strconv"
	"strings"
)

func readHostPressure() (map[int][]int, bool) {
	raw, _ := os.ReadFile("/proc/meminfo")
	var total, available int
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total, _ = strconv.Atoi(f[1])
		case "MemAvailable:":
			available, _ = strconv.Atoi(f[1])
		}
	}
	low := total > 0 && available > 0 && available < total/20
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, low
	}
	children := map[int][]int{}
	for _, dir := range dirs {
		pid, err := strconv.Atoi(dir.Name())
		if err != nil {
			continue
		}
		stat, _ := os.ReadFile("/proc/" + dir.Name() + "/stat")
		fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		if len(fields) > 1 {
			parent, _ := strconv.Atoi(fields[1])
			children[parent] = append(children[parent], pid)
		}
	}
	return children, low
}
