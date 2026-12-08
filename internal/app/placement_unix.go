//go:build darwin || linux

package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// devicePower is "ac", "battery" or "unknown".
func devicePower() string {
	switch runtime.GOOS {
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "pmset", "-g", "batt").Output()
		if err != nil {
			return "unknown"
		}
		s := string(out)
		switch {
		case strings.Contains(s, "'AC Power'"):
			return "ac"
		case strings.Contains(s, "'Battery Power'"):
			return "battery"
		}
	case "linux":
		supplies, _ := filepath.Glob("/sys/class/power_supply/*")
		battery := false
		for _, d := range supplies {
			kind, _ := os.ReadFile(filepath.Join(d, "type"))
			online, _ := os.ReadFile(filepath.Join(d, "online"))
			switch strings.TrimSpace(string(kind)) {
			case "Mains":
				if strings.TrimSpace(string(online)) == "1" {
					return "ac"
				}
			case "Battery":
				battery = true
			}
		}
		if !battery {
			return "ac" // a desktop or server without a battery
		}
		return "battery"
	}
	return "unknown"
}

// deviceLoad is the 1-minute load average per CPU.
func deviceLoad() float64 {
	var first string
	switch runtime.GOOS {
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "sysctl", "-n", "vm.loadavg").Output()
		if err != nil {
			return 0
		}
		f := strings.Fields(strings.Trim(strings.TrimSpace(string(out)), "{}"))
		if len(f) > 0 {
			first = f[0]
		}
	case "linux":
		raw, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return 0
		}
		if f := strings.Fields(string(raw)); len(f) > 0 {
			first = f[0]
		}
	}
	v, err := strconv.ParseFloat(first, 64)
	if err != nil {
		return 0
	}
	return v / float64(max(runtime.NumCPU(), 1))
}

// freeDisk is the space left for an unprivileged user where dir lives.
func freeDisk(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
