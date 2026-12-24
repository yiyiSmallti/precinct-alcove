//go:build !linux || android

package sbinit

import (
	"fmt"
	"os"
)

// InitMain only exists inside a Linux sandbox.
func InitMain(args []string) {
	fmt.Fprintln(os.Stderr, "sandbox init only runs inside a Linux sandbox")
	os.Exit(2)
}
