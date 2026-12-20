//go:build !windows

package proctree

import "os/exec"

// StartContained starts a command prepared by OwnProcessGroup.
func StartContained(cmd *exec.Cmd) error { return cmd.Start() }

func EndContained(cmd *exec.Cmd) { _ = KillTree(cmd) }
