//go:build !windows

package app

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func processSamples(ctx context.Context) (map[int]Sample, error) {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-A", "-o", "pid=,ppid=,%cpu=,rss=")
	cmd.Env = []string{"LC_ALL=C"}
	b, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	out := map[int]Sample{}
	for line := range strings.SplitSeq(string(b), "\n") {
		var pid int
		var sm Sample
		if n, _ := fmt.Sscan(line, &pid, &sm.Parent, &sm.CPU, &sm.RSS); n == 4 {
			sm.RSS *= 1024
			out[pid] = sm
		}
	}
	return out, nil
}
