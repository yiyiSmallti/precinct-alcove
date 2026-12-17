//go:build !windows

package runtime

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type processRow struct {
	pid, parent, group int
	start, cpu         string
}

func processTable() []processRow {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,lstart=,time=").Output()
	if err != nil {
		return nil
	}
	var rows []processRow
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 9 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		parent, _ := strconv.Atoi(f[1])
		group, _ := strconv.Atoi(f[2])
		if pid > 0 {
			rows = append(rows, processRow{pid, parent, group, strings.Join(f[3:8], " "), f[8]})
		}
	}
	return rows
}

// Include children which started a new process group, and group members
// whose immediate parent has already exited.
func descendants(rows []processRow, leaders []int) map[int][]processRow {
	if len(rows) == 0 {
		return nil
	}
	children := map[int][]processRow{}
	result := map[int][]processRow{}
	for _, leader := range leaders {
		result[leader] = nil
	}
	for _, row := range rows {
		parent := row.parent
		if _, ok := result[row.group]; ok {
			parent = row.group
		}
		if parent != row.pid {
			children[parent] = append(children[parent], row)
		}
	}
	for leader := range result {
		queue := children[leader]
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			result[leader] = append(result[leader], next)
			queue = append(queue, children[next.pid]...)
		}
	}
	return result
}

// A sleeping child alone is not evidence of progress.
func ChildActivity(leaders []int) map[int]string {
	if len(leaders) == 0 {
		return nil
	}
	out := map[int]string{}
	for leader, rows := range descendants(processTable(), leaders) {
		var sample strings.Builder
		for _, row := range rows {
			sample.WriteString(strconv.Itoa(row.pid) + ":" + row.cpu + ";")
		}
		out[leader] = sample.String()
	}
	return out
}

// Save identities before shutdown: once the leader is gone, a detached
// child no longer has a parent chain back to the runtime. Never signal a
// reused PID, or an entire group that we did not create.
func collectDetached(pid int) func() {
	detached := map[int]string{}
	for _, row := range descendants(processTable(), []int{pid})[pid] {
		if row.group != pid {
			detached[row.pid] = row.start
		}
	}
	return func() {
		if len(detached) == 0 {
			return
		}
		for _, row := range processTable() {
			if detached[row.pid] == row.start {
				_ = kill(row.pid)
			}
		}
	}
}
