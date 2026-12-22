package app

import (
	"context"
	"crypto/rand"
	"errors"
	"runtime"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type Sample struct {
	marker      string
	PID, Parent int
	CPU         float64
	RSS         int64
}

func (s Sample) Available() bool { return s.RSS > 0 }

// Count descendants too: most work happens in the CLI below the adapter.
func (s Sample) tree(pid int, all map[int]Sample) Sample {
	seen := map[int]bool{pid: true}
	for child, process := range all {
		if child == pid {
			continue
		}
		parent := process.Parent
		for steps := 0; parent > 0 && steps < len(all); steps++ {
			if seen[parent] {
				s.CPU += process.CPU
				s.RSS += process.RSS
				seen[child] = true
				break
			}
			p, ok := all[parent]
			if !ok || parent == p.Parent {
				break
			}
			parent = p.Parent
		}
	}
	return s
}

type RuntimeUsage struct {
	alrt.Info
	PID int
	Sample
}

// MyGo owns the Windows pseudo-console and does not expose its PID.
// Tag only the PowerShell command that Launch constructs, never a user's
// arguments. The random tag is for display attribution, never termination.
func MarkTerminal(command []string) string {
	id := rand.Text()
	if runtime.GOOS == "windows" && len(command) >= 2 && command[len(command)-2] == "-Command" {
		command[len(command)-1] += " # AlcoveTerm-" + id
	}
	return id
}

func (a *App) Resources(terminals map[string]int) ([]RuntimeUsage, map[string]Sample, error) {
	var result []RuntimeUsage
	for _, rt := range a.RunningRuntimes() {
		if p := a.Runtimes.ByID(rt.ID); p != nil {
			result = append(result, RuntimeUsage{Info: rt, PID: p.Pid()})
		}
	}
	if len(result)+len(terminals) == 0 {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	samples, err := processSamples(ctx)
	for i, r := range result {
		if sm, ok := samples[r.PID]; ok {
			result[i].Sample = sm.tree(r.PID, samples)
		}
	}
	terms := map[string]Sample{}
	for pid, sm := range samples {
		if _, ok := terminals[sm.marker]; sm.marker != "" && ok {
			terminals[sm.marker] = pid
		}
	}
	for id, pid := range terminals {
		if sm, ok := samples[pid]; ok {
			sm.PID = pid
			terms[id] = sm.tree(pid, samples)
		}
	}
	return result, terms, err
}

func (a *App) EndRuntime(r RuntimeUsage) error {
	p := a.Runtimes.ByID(r.ID)
	if p == nil || p.Pid() != r.PID {
		return errors.New("进程已退出或已替换")
	}
	return p.Stop(alrt.DefaultStopGrace)
}
