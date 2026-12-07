package sandbox

// InitArg is the first argument with which the Alcove binary runs as the
// init process of a Linux sandbox (InitMain). main dispatches on it before
// anything else starts.
const InitArg = "__alcove-sandbox-init"

// IsInit reports whether args ask for InitMain.
func IsInit(args []string) bool { return len(args) > 1 && args[1] == InitArg }
