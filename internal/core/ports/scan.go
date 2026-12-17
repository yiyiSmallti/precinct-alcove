package ports

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	defaultMaxPorts    = 200
	scanCommandTimeout = 5 * time.Second
)

var platformScanFn = scanPlatform

type platformListeningScan struct {
	raw               []RawPort
	procs             map[int]Process
	metadataAvailable bool
	unavailable       string
}

func runScanCommand(ctx context.Context, name string, args ...string) (string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	commandCtx, cancel := context.WithTimeout(ctx, scanCommandTimeout)
	defer cancel()
	command := exec.CommandContext(commandCtx, name, args...)
	hideConsole(command)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if err != nil && errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
		return stdout.String(), stderr.String(), context.DeadlineExceeded
	}
	return stdout.String(), stderr.String(), err
}

func noOutputExit(err error, stdout, stderr string) bool {
	if err == nil {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 &&
		strings.TrimSpace(stdout) == "" && strings.TrimSpace(stderr) == "" {
		return true
	}
	return false
}

// Scan lists the local listening TCP ports and attributes each to a
// workspace, a container, or neither. ctx bounds the platform commands.
func Scan(ctx context.Context, req ScanRequest) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	result := Result{Platform: runtime.GOOS, ScannedAt: time.Now().UTC(), Ports: []Port{}}
	platformScan := platformScanFn(ctx, req)
	if platformScan.unavailable != "" {
		result.UnavailableReason = platformScan.unavailable
		return result
	}
	raw := DedupeRawPorts(platformScan.raw)
	attributed := Attribute(raw, platformScan.procs, req.Targets)
	if req.Advertised != nil {
		if platformScan.metadataAvailable {
			observations := map[string][]ListenerObservation{}
			for _, target := range req.Targets {
				if target.WorkspaceID == "" {
					continue
				}
				if _, ok := observations[target.WorkspaceID]; !ok {
					observations[target.WorkspaceID] = nil
				}
			}
			for _, port := range attributed {
				if port.Owner == nil || port.Owner.WorkspaceID == "" {
					continue
				}
				observations[port.Owner.WorkspaceID] = append(observations[port.Owner.WorkspaceID],
					ListenerObservation{Port: port.Port, PID: port.PID})
			}
			req.Advertised.ReconcileWorkspaces(observations)
		}
		for i := range attributed {
			port := &attributed[i]
			if port.Kind != KindWorkspace || port.Owner == nil {
				continue
			}
			advertised := req.Advertised.Lookup(port.Owner.WorkspaceID, port.Port, port.PID)
			if advertised == nil {
				continue
			}
			port.AdvertisedURL = advertised.Origin
			port.Protocol = advertised.Protocol
		}
	}
	maxPorts := req.MaxPorts
	if maxPorts <= 0 {
		maxPorts = defaultMaxPorts
	}
	if len(attributed) > maxPorts {
		attributed = attributed[:maxPorts]
	}
	if attributed == nil {
		attributed = []Port{}
	}
	result.Ports = attributed
	return result
}
