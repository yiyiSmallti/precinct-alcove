//go:build !windows

package layers

import (
	"errors"
	"strconv"
	"strings"
	"syscall"
)

// ownerGone reads a mount holder's owner evidence the way LayerFS records
// it (owner_tokens in layerfs-store-service): owner_runtime
// "pid:<pid>@<start>[@ns:<pid namespace>]" and owner_boot
// "boot:<boot id, 32 hex>:<suffix>". It is true only when the evidence
// proves the owner gone; missing or unreadable evidence (no "pid:", a start
// or boot recorded as 0/unknown, another PID namespace) counts as alive.
//
// Alcove's LayerFS stores are local SQLite files under its data directory,
// so every holder was taken on this machine: an owner from another boot is
// gone (LayerFS's own admission adopts it the same way), and in this boot
// its pid names a process here — gone when no process has the pid, or the
// process under it started at another time (the pid was reused).
func ownerGone(owner, boot string) bool {
	rest, ok := strings.CutPrefix(owner, "pid:")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "@")
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 {
		return false
	}
	var start uint64
	if len(parts) > 1 {
		start, _ = strconv.ParseUint(parts[1], 10, 64)
	}
	for _, p := range parts[1:] {
		if ns, ok := strings.CutPrefix(p, "ns:"); ok {
			if mine := pidNamespace(); mine == "" || mine != ns {
				return false
			}
		}
	}
	if id, ok := bootID(boot); ok {
		if mine := thisBoot(); mine != "" && mine != id {
			return true
		} else if mine == "" {
			return false
		}
	}
	err = syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return true
	}
	if start != 0 {
		if now, ok := processStart(pid); ok && now != start {
			return true
		}
	}
	return false
}

// bootID is the boot id of an owner_boot "boot:<hex>:<suffix>"; false for
// one recorded as unknown.
func bootID(boot string) (string, bool) {
	rest, ok := strings.CutPrefix(boot, "boot:")
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, ":")
	if len(id) != 32 || id == "unknown" {
		return "", false
	}
	return strings.ToLower(id), true
}

// hexBoot formats a boot id as LayerFS does ({:032x}).
func hexBoot(uuidText string) string {
	h := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(strings.TrimRight(uuidText, "\x00")), "-", ""))
	if len(h) != 32 {
		return ""
	}
	if _, err := strconv.ParseUint(h[:16], 16, 64); err != nil {
		return ""
	}
	if _, err := strconv.ParseUint(h[16:], 16, 64); err != nil {
		return ""
	}
	return h
}
