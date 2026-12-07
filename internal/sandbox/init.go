package sandbox

import "github.com/yiyiSmallti/precinct-alcove/internal/sandbox/sbinit"

// InitArg, InitBinary, IsInit and InitMain are sbinit's, for cmd/alcove.
const (
	InitArg    = sbinit.InitArg
	InitBinary = sbinit.InitBinary
)

// IsInit reports whether args ask for InitMain.
func IsInit(args []string) bool { return sbinit.IsInit(args) }

// InitMain runs the sandbox's init process and exits.
func InitMain(args []string) { sbinit.InitMain(args) }
