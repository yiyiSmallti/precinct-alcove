package netproxy

import (
	"context"
	"os/exec"
	"time"
)

func ReadSystem(ctx context.Context) (System, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return System{}, err
	}
	return ParseMacOS(string(out)), nil
}
