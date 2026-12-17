//go:build !windows

package app

import "syscall"

func execGitCLI(bin string, args, env []string) error {
	return syscall.Exec(bin, append([]string{bin}, args...), env)
}
