package cli

import (
	"os"
	"strings"
)

// appEnv is the environment of an app started by the command: without what
// the agent's own session was given.
func appEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ALCOVE_") && !strings.HasPrefix(kv, "ALCOVE_DATA_DIR=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
