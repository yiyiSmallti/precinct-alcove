//go:build linux

package ports

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func scanPlatform(ctx context.Context, req ScanRequest) platformListeningScan {
	tcp4, err4 := os.ReadFile("/proc/net/tcp")
	tcp6, err6 := os.ReadFile("/proc/net/tcp6")
	if err4 != nil && err6 != nil {
		return platformListeningScan{unavailable: "无法读取本机监听端口"}
	}
	ownUID := os.Getuid()
	var listeners []ProcNetListener
	if err4 == nil {
		listeners = append(listeners, ParseProcNetTcp(string(tcp4), ownUID)...)
	}
	if err6 == nil {
		listeners = append(listeners, ParseProcNetTcp(string(tcp6), ownUID)...)
	}
	inodes := map[uint64]bool{}
	for _, listener := range listeners {
		if listener.Inode != 0 {
			inodes[listener.Inode] = true
		}
	}
	owners := linuxSocketOwners(inodes)
	raw := make([]RawPort, 0, len(listeners))
	for _, listener := range listeners {
		raw = append(raw, RawPort{
			Host:     listener.Host,
			Port:     listener.Port,
			PID:      owners[listener.Inode],
			SocketID: strconv.FormatUint(listener.Inode, 10),
		})
	}
	raw = DedupeRawPorts(raw)

	procs := map[int]Process{}
	for i := range raw {
		if raw[i].PID <= 0 {
			continue
		}
		info, ok := linuxReadProcess(raw[i].PID)
		if !ok {
			continue
		}
		raw[i].ProcessName = info.Name
		raw[i].CommandLine = info.CommandLine
		raw[i].Cwd = info.Cwd
		procs[raw[i].PID] = info
		linuxAddAncestors(procs, info.PPID)
	}
	return platformListeningScan{raw: raw, procs: procs, metadataAvailable: true}
}

func linuxSocketOwners(inodes map[uint64]bool) map[uint64]int {
	owners := map[uint64]int{}
	if len(inodes) == 0 {
		return owners
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return owners
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := filepath.Join("/proc", entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
				continue
			}
			inode, err := strconv.ParseUint(target[len("socket:["):len(target)-1], 10, 64)
			if err != nil {
				continue
			}
			if inodes[inode] {
				owners[inode] = pid
			}
		}
	}
	return owners
}

func linuxReadProcess(pid int) (Process, bool) {
	base := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(base, "stat"))
	if err != nil {
		return Process{}, false
	}
	ppid, _ := ParseProcStatPPID(string(stat))
	comm, _ := os.ReadFile(filepath.Join(base, "comm"))
	cmdline, _ := os.ReadFile(filepath.Join(base, "cmdline"))
	cwd, _ := os.Readlink(filepath.Join(base, "cwd"))
	name := strings.TrimSpace(string(comm))
	command := strings.TrimSpace(strings.ReplaceAll(string(cmdline), "\x00", " "))
	if name == "" && command != "" {
		first := strings.SplitN(command, " ", 2)[0]
		name = filepath.Base(first)
	}
	return Process{
		PID:         pid,
		PPID:        ppid,
		Name:        name,
		CommandLine: command,
		Cwd:         cwd,
	}, true
}

func linuxAddAncestors(procs map[int]Process, start int) {
	seen := map[int]bool{}
	cur := start
	for cur > 1 && !seen[cur] && len(seen) < 64 {
		seen[cur] = true
		if existing, ok := procs[cur]; ok {
			if existing.PPID > 0 {
				cur = existing.PPID
				continue
			}
		}
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", cur))
		if err != nil {
			return
		}
		ppid, ok := ParseProcStatPPID(string(stat))
		if !ok {
			return
		}
		existing := procs[cur]
		existing.PID = cur
		existing.PPID = ppid
		procs[cur] = existing
		cur = ppid
	}
}
