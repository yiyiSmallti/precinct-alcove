//go:build windows

package ports

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func scanPlatform(ctx context.Context, req ScanRequest) platformListeningScan {
	netOut, _, netErr := runScanCommand(ctx, windowsSystem32Binary("netstat.exe"), "-ano")
	if netErr != nil && strings.TrimSpace(netOut) == "" {
		return platformListeningScan{unavailable: "无法读取本机监听端口"}
	}
	raw := ParseNetstatListeningOutput(netOut)
	procs, metadataOK := windowsProcessTable(ctx)
	type processContext struct{ cwd, session string }
	contexts := map[int]processContext{}
	for i := range raw {
		pc, read := contexts[raw[i].PID]
		if !read {
			pc.cwd, pc.session = windowsProcessContext(raw[i].PID)
			contexts[raw[i].PID] = pc
		}
		raw[i].Cwd, raw[i].Session = pc.cwd, pc.session
		if info, ok := procs[raw[i].PID]; ok {
			raw[i].ProcessName = info.Name
			raw[i].CommandLine = info.CommandLine
		}
	}
	if req.RequireMetadata && !metadataOK {
		return platformListeningScan{unavailable: "无法读取进程信息"}
	}
	return platformListeningScan{raw: raw, procs: procs, metadataAvailable: metadataOK}
}

func windowsProcessTable(ctx context.Context) (map[int]Process, bool) {
	const script = "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,Name,CommandLine | ConvertTo-Json -Compress -Depth 2"
	for _, shell := range []string{"powershell.exe", "pwsh.exe", "pwsh"} {
		out, _, err := runScanCommand(ctx, shell, "-NoProfile", "-NonInteractive", "-Command", script)
		if err != nil {
			continue
		}
		if procs, err := ParseWindowsProcessJSON(out); err == nil && len(procs) > 0 {
			return procs, true
		}
	}
	out, _, err := runScanCommand(ctx, windowsSystem32Binary("tasklist.exe"), "/FO", "CSV", "/NH")
	if err == nil {
		return ParseTasklistCSV(out), false
	}
	return map[int]Process{}, false
}

func windowsSystem32Binary(name string) string {
	if root := os.Getenv("SystemRoot"); root != "" {
		candidate := filepath.Join(root, "System32", name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return name
}
