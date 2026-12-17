//go:build !windows

package app

import (
	"context"
	"reflect"
	"testing"
)

func TestAutomationPrecheckUnixShell(t *testing.T) {
	cmd := autoPrecheckCommand(context.Background(), `printf '%s' ok`)
	if len(cmd.Args) != 3 || !reflect.DeepEqual(cmd.Args, []string{"/bin/sh", "-c", `printf '%s' ok`}) {
		t.Fatalf("args %q", cmd.Args)
	}
}
