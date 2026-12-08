// Command alcove-sandbox-init is the init process of a Linux bot sandbox
// (internal/sandbox): it forwards the sandbox's loopback proxy port to the
// host proxy and runs the command. Alcove looks for it next to its own
// executable; it does nothing outside a sandbox.
package main

import (
	"os"

	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox/sbinit"
)

func main() {
	// Called as <init> InitArg <port> <socket> -- argv, like Alcove itself.
	sbinit.InitMain(os.Args)
}
