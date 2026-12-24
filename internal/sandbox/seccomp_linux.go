//go:build linux && !android

package sandbox

import (
	"encoding/binary"
	"fmt"
	"runtime"

	"golang.org/x/sys/unix"
)

// deniedSyscalls fail with EPERM inside the sandbox: debugging other
// processes, the kernel keyring, mounts and namespaces, BPF, perf, modules
// and other host-level operations a bot has no use for.
var deniedSyscalls = []uintptr{
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_SETNS, unix.SYS_UNSHARE,
	unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD, unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE,
	unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_REBOOT, unix.SYS_ACCT,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
}

// cloneNamespaces are the clone flags that would create new namespaces.
const cloneNamespaces = unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWNET | unix.CLONE_NEWPID |
	unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWCGROUP

const (
	bpfLdWAbs = 0x20 // BPF_LD | BPF_W | BPF_ABS
	bpfJeqK   = 0x15 // BPF_JMP | BPF_JEQ | BPF_K
	bpfJgeK   = 0x35 // BPF_JMP | BPF_JGE | BPF_K
	bpfJsetK  = 0x45 // BPF_JMP | BPF_JSET | BPF_K
	bpfRetK   = 0x06 // BPF_RET | BPF_K

	retAllow       = 0x7fff0000
	retKillProcess = 0x80000000
	retErrno       = 0x00050000
)

type insn struct {
	code   uint16
	jt, jf uint8
	k      uint32
	// to names the target of jt ("" falls through).
	to string
}

// seccompFilter is a classic BPF program for bwrap --seccomp: a wrong
// architecture is killed, the denied calls return EPERM, clone3 returns
// ENOSYS (so libc falls back to clone, whose flags can be checked) and
// clone with namespace flags returns EPERM.
func seccompFilter() ([]byte, error) {
	var arch uint32
	switch runtime.GOARCH {
	case "amd64":
		arch = 0xC000003E // AUDIT_ARCH_X86_64
	case "arm64":
		arch = 0xC00000B7 // AUDIT_ARCH_AARCH64
	default:
		return nil, fmt.Errorf("bot 沙盒不支持 %s 架构", runtime.GOARCH)
	}
	p := []insn{
		{code: bpfLdWAbs, k: 4},
		{code: bpfJeqK, k: arch, jt: 1},
		{code: bpfRetK, k: retKillProcess},
		{code: bpfLdWAbs, k: 0},
	}
	if runtime.GOARCH == "amd64" {
		p = append(p, insn{code: bpfJgeK, k: 0x40000000, to: "eperm"}) // x32 ABI
	}
	for _, nr := range deniedSyscalls {
		p = append(p, insn{code: bpfJeqK, k: uint32(nr), to: "eperm"})
	}
	p = append(p,
		insn{code: bpfJeqK, k: uint32(unix.SYS_CLONE3), to: "enosys"},
		insn{code: bpfJeqK, k: uint32(unix.SYS_CLONE), to: "clone"},
		insn{code: bpfRetK, k: retAllow},
	)
	labels := map[string]int{}
	labels["clone"] = len(p)
	p = append(p,
		insn{code: bpfLdWAbs, k: 16}, // args[0], low 32 bits
		insn{code: bpfJsetK, k: uint32(cloneNamespaces), to: "eperm"},
		insn{code: bpfRetK, k: retAllow},
	)
	labels["eperm"] = len(p)
	p = append(p, insn{code: bpfRetK, k: retErrno | uint32(unix.EPERM)})
	labels["enosys"] = len(p)
	p = append(p, insn{code: bpfRetK, k: retErrno | uint32(unix.ENOSYS)})

	out := make([]byte, 0, 8*len(p))
	for i, in := range p {
		if in.to != "" {
			d := labels[in.to] - i - 1
			if d < 0 || d > 255 {
				return nil, fmt.Errorf("seccomp jump out of range")
			}
			in.jt = uint8(d)
		}
		out = binary.LittleEndian.AppendUint16(out, in.code)
		out = append(out, in.jt, in.jf)
		out = binary.LittleEndian.AppendUint32(out, in.k)
	}
	return out, nil
}
