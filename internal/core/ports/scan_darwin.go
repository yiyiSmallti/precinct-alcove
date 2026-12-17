//go:build darwin

package ports

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

func scanPlatform(ctx context.Context, req ScanRequest) platformListeningScan {
	lsofOut, lsofErrOut, lsofErr := runScanCommand(ctx, "/usr/sbin/lsof",
		"-O", "-b", "-w", "-nP", "-iTCP", "-sTCP:LISTEN", "-F", "pcnd")
	var raw []RawPort
	if lsofErr == nil || noOutputExit(lsofErr, lsofOut, lsofErrOut) {
		raw = ParseLsofListeningOutput(lsofOut)
	} else {
		if req.RequireMetadata {
			return platformListeningScan{unavailable: "无法读取本机监听端口"}
		}
		netOut, _, netErr := runScanCommand(ctx, "/usr/sbin/netstat", "-aln", "-p", "tcp")
		if netErr != nil && strings.TrimSpace(netOut) == "" {
			return platformListeningScan{unavailable: "无法读取本机监听端口"}
		}
		return platformListeningScan{raw: ParseDarwinNetstatListeners(netOut), metadataAvailable: false}
	}

	procs := map[int]Process{}
	metadataAvailable := true
	psOut, _, psErr := runScanCommand(ctx, "/bin/ps", "-axww", "-o", "pid=,ppid=,command=")
	if psErr == nil {
		procs = ParsePsTable(psOut)
	} else {
		metadataAvailable = false
	}

	pidSet := map[int]bool{}
	for _, port := range raw {
		if port.PID > 0 {
			pidSet[port.PID] = true
		}
	}
	cwdByPID := map[int]string{}
	if len(pidSet) > 0 {
		pids := make([]int, 0, len(pidSet))
		for pid := range pidSet {
			pids = append(pids, pid)
		}
		sort.Ints(pids)
		pidText := make([]string, 0, len(pids))
		for _, pid := range pids {
			pidText = append(pidText, strconv.Itoa(pid))
		}
		cwdOut, cwdErrOut, cwdErr := runScanCommand(ctx, "/usr/sbin/lsof",
			"-O", "-b", "-w", "-a", "-p", strings.Join(pidText, ","), "-d", "cwd", "-Fn")
		if cwdErr == nil || noOutputExit(cwdErr, cwdOut, cwdErrOut) {
			cwdByPID = ParseLsofCwdOutput(cwdOut)
		} else {
			metadataAvailable = false
		}
	}
	if req.RequireMetadata && !metadataAvailable {
		return platformListeningScan{unavailable: "无法读取进程信息"}
	}

	for i := range raw {
		info, ok := procs[raw[i].PID]
		if ok {
			if raw[i].ProcessName == "" {
				raw[i].ProcessName = info.Name
			}
			if raw[i].CommandLine == "" {
				raw[i].CommandLine = info.CommandLine
			}
		}
		if cwd := cwdByPID[raw[i].PID]; cwd != "" {
			raw[i].Cwd = cwd
		}
	}
	return platformListeningScan{raw: raw, procs: procs, metadataAvailable: metadataAvailable}
}
