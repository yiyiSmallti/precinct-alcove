//go:build darwin

package ports

import (
	"context"
	"errors"
	"os/exec"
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
		folders, ok := darwinFolders(ctx, pids)
		if !ok {
			metadataAvailable = false
		}
		cwdByPID = folders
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

// darwinFolders reads the working directories of pids; false when lsof could
// not be run.
func darwinFolders(ctx context.Context, pids []int) (map[int]string, bool) {
	list := make([]string, 0, len(pids))
	for _, pid := range pids {
		list = append(list, strconv.Itoa(pid))
	}
	out, _, err := runScanCommand(ctx, "/usr/sbin/lsof",
		"-O", "-b", "-w", "-a", "-p", strings.Join(list, ","), "-d", "cwd", "-Fn")
	// lsof exits 1 when one of the processes is gone by now, having printed
	// the folders of the rest.
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		return map[int]string{}, false
	}
	return ParseLsofCwdOutput(out), true
}
