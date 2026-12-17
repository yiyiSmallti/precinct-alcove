package app

import "os/exec"

// interruptTree does nothing: a program without a console gets no Ctrl-C.
func interruptTree(*exec.Cmd) {}
