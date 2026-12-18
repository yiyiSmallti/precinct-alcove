package app

import "golang.org/x/sys/unix"

func readHostPressure() (map[int][]int, bool) {
	level, _ := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, level >= 2
	}
	children := map[int][]int{}
	for _, p := range rows {
		parent := int(p.Eproc.Ppid)
		children[parent] = append(children[parent], int(p.Proc.P_pid))
	}
	return children, level >= 2
}
