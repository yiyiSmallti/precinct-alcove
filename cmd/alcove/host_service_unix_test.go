//go:build !windows

package main

import (
	"strings"
	"testing"
)

func TestHostUnits(t *testing.T) {
	for _, tc := range []struct{ platform, want string }{{"darwin", "a&amp;b %i"}, {"linux", "a&b %%i"}} {
		_, body, err := hostUnit(tc.platform, "/opt/a&b %i/alcove", "/tmp/user path")
		if err != nil || !strings.Contains(body, tc.want) || !strings.Contains(body, "--quiet") || !strings.Contains(body, "ALCOVE_DATA_DIR") {
			t.Fatal(body, err)
		}
		if _, _, err = hostUnit(tc.platform, "/opt/name\nExecStart=/bad", "/x"); err == nil {
			t.Fatal("newline in unit")
		}
	}
}
