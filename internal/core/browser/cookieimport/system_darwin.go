package cookieimport

import (
	"context"
	"os/exec"
	"strings"
)

// keychainPassword has macOS ask the user, who sees the system's own dialog.
func keychainPassword(ctx context.Context, service, account string) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-w", "-s", service, "-a", account).Output()
	if err != nil {
		return "", ErrDenied
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func unprotect([]byte) ([]byte, error) { return nil, ErrDenied }

func inUse(error) bool { return false }
