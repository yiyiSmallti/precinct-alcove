package app

import (
	"context"
	"os"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// hostPressure reads the process table and whether memory is low. Tests
// replace it: the host's real memory would pause their task starts.
var hostPressure = readHostPressure

// pressureEvery spaces the samples: each lists the whole process table.
const pressureEvery = 3 * time.Second

// Only sustained descendant growth trips admission. Unknown measurements
// never count as a new surge; a high but stable process count is harmless.
type pressureMonitor struct {
	read          func() (map[int][]int, bool) // nil: hostPressure
	at, since     time.Time
	count, rising int
	growth        bool
	next          time.Time
}

func descendants(children map[int][]int, root int) int {
	seen := map[int]bool{root: true}
	todo := []int{root}
	for len(todo) > 0 {
		pid := todo[0]
		todo = todo[1:]
		for _, child := range children[pid] {
			if !seen[child] {
				seen[child] = true
				todo = append(todo, child)
			}
		}
	}
	return len(seen) - 1
}

func (m *pressureMonitor) sample(now time.Time, n int, low bool) string {
	if n >= 0 {
		elapsed := now.Sub(m.at)
		if !m.at.IsZero() && elapsed > 0 && float64(n-m.count) >= 40*elapsed.Seconds() {
			if m.rising == 0 {
				m.since = m.at
			}
			m.rising++
			m.growth = m.rising >= 3 && now.Sub(m.since) >= 10*time.Second
		} else {
			m.rising = 0
			m.growth = false
		}
		m.at, m.count = now, n
	}
	if low {
		return "系统内存紧张，暂停启动"
	}
	if m.growth {
		return "子进程数量增长过快，暂停启动"
	}
	return ""
}

func (m *pressureMonitor) update(ctx context.Context, db *sched.Scheduler) {
	if now := time.Now(); ctx.Err() != nil || now.Before(m.next) {
		return
	} else {
		m.next = now.Add(pressureEvery)
	}
	read := m.read
	if read == nil {
		read = hostPressure
	}
	children, low := read()
	n := -1
	if children != nil {
		n = descendants(children, os.Getpid())
	}
	db.SetPressure(m.sample(time.Now(), n, low))
}
