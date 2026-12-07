//go:build !linux

package sandbox

import (
	"fmt"
	"os"
)

// InitMain only exists inside a Linux sandbox.
func InitMain(args []string) {
	fmt.Fprintln(os.Stderr, "sandbox init only runs inside a Linux sandbox")
	os.Exit(2)
}
