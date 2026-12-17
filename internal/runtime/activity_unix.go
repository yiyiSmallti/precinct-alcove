//go:build !windows

package runtime

import (
	"context"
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
	b, err := psCommand(ctx, "-A", "-o", "pid=,ppid=,pgid=,lstart=,time=").Output()
	if err != nil {
		return nil
	}
	return parseProcessTable(string(b))
}

func parseProcessTable(out string) []processRow {
	var rows []processRow
	for _, line := range strings.Split(out, "\n") {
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

// sampleProcesses describes what the children of each process have done so
// far. A sleeping child alone is not evidence of progress. It also keeps the
// identities of children outside the process's own group: once the runtime
// has crashed, nothing else leads back to them.
func sampleProcesses(ps []*Process) map[string]string {
	rows := processTable()
	if len(ps) == 0 || len(rows) == 0 {
		return nil
	}
	leaders := make([]int, len(ps))
	for i, p := range ps {
		leaders[i] = p.Pid()
	}
	found := descendants(rows, leaders)
	out := make(map[string]string, len(ps))
	for i, p := range ps {
		var sample strings.Builder
		for _, row := range found[leaders[i]] {
			sample.WriteString(strconv.Itoa(row.pid) + ":" + row.cpu + ";")
		}
		out[p.ID] = sample.String()
		p.noteDetached(rows, found[leaders[i]])
	}
	return out
}

// noteDetached remembers p's descendants outside its group. One seen before
// stays known after the shell that started it has gone, and so do its own
// children, until it ends itself.
func (p *Process) noteDetached(rows, found []processRow) {
	pid := p.Pid()
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.exited:
		return
	default:
	}
	known := map[int]string{}
	for _, row := range found {
		if row.group != pid {
			known[row.pid] = row.start
		}
	}
	for _, row := range rows {
		if p.detached[row.pid] == row.start {
			known[row.pid] = row.start
		}
	}
	for grew := true; grew; {
		grew = false
		for _, row := range rows {
			if _, ok := known[row.pid]; !ok && known[row.parent] != "" && row.group != pid {
				known[row.pid], grew = row.start, true
			}
		}
	}
	p.detached = known
}

// endDetached ends the descendants outside p's group. Never signal a reused
// PID, or an entire group that we did not create.
func (p *Process) endDetached() {
	p.mu.Lock()
	known := p.detached
	p.detached = nil
	p.mu.Unlock()
	killKnown(known)
}

// captureDetached takes a last look while the runtime still leads to its
// children; endDetached ends them once it is gone.
func (p *Process) captureDetached() { sampleProcesses([]*Process{p}) }

func killKnown(known map[int]string) {
	if len(known) == 0 {
		return
	}
	for _, row := range processTable() {
		if start, ok := known[row.pid]; ok && start == row.start {
			_ = kill(row.pid)
		}
	}
}

// collectDetached is the same for an orphan of an earlier Alcove, which has
// no Process. Call it before the leader is ended.
func collectDetached(pid int) func() {
	known := map[int]string{}
	for _, row := range descendants(processTable(), []int{pid})[pid] {
		if row.group != pid {
			known[row.pid] = row.start
		}
	}
	return func() { killKnown(known) }
}
