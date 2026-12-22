package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func processSamples(ctx context.Context) (map[int]Sample, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf(`$tags=@{}
Get-CimInstance Win32_Process -Filter "ParentProcessId=%d" | ForEach-Object {
 if ($_.CommandLine -match '# AlcoveTerm-([a-zA-Z0-9]+)"?$') { $tags[[int]$_.ProcessId]=$Matches[1] }
}
Get-CimInstance Win32_PerfFormattedData_PerfProc_Process | ForEach-Object {
 "$($_.IDProcess) $($_.CreatingProcessID) $($_.PercentProcessorTime) $($_.WorkingSet) $($tags[[int]$_.IDProcess])"
}`, os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	b, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	out := map[int]Sample{}
	for line := range strings.SplitSeq(string(b), "\n") {
		var pid int
		var sm Sample
		if n, _ := fmt.Sscan(line, &pid, &sm.Parent, &sm.CPU, &sm.RSS, &sm.marker); n >= 4 && pid > 0 {
			out[pid] = sm
		}
	}
	return out, nil
}
