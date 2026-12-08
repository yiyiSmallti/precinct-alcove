// Package sbinit is the init process of a Linux bot sandbox. It has no
// dependencies beyond the standard library, so cmd/alcove-sandbox-init
// stays a small static binary.
package sbinit

// InitArg is the first argument with which the Alcove binary runs as the
// init process of a Linux sandbox (InitMain). main dispatches on it before
// anything else starts.
const InitArg = "__alcove-sandbox-init"

// IsInit reports whether args ask for InitMain.
func IsInit(args []string) bool { return len(args) > 1 && args[1] == InitArg }

// InitBinary is the stand-alone init executable (cmd/alcove-sandbox-init).
const InitBinary = "alcove-sandbox-init"
