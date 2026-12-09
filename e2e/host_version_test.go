//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// alcoveVersion is the version these tests run the host as: the one in the
// repository's mygo.json, the same value a release build reports
// (cmd/alcove takes it from mygo.json). First-party plugins pin alcove.host
// to released versions, so a fixed literal here stops matching them as soon
// as a plugin raises its lower bound.
// ALCOVE_E2E_ALCOVE_VERSION overrides it: e2e/org.sh sets it to the release
// a branch's merge will publish when the sibling plugin branches already ask
// for that release.
var alcoveVersion = readAlcoveVersion()

func readAlcoveVersion() string {
	if v := os.Getenv("ALCOVE_E2E_ALCOVE_VERSION"); v != "" {
		return v
	}
	_, file, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "mygo.json"))
	if err != nil {
		panic(fmt.Sprintf("e2e: read mygo.json: %v", err))
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Version == "" {
		panic(fmt.Sprintf("e2e: mygo.json has no version (%v)", err))
	}
	return m.Version
}
