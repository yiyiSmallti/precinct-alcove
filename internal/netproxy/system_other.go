//go:build !darwin && !windows

package netproxy

import "context"

func ReadSystem(ctx context.Context) (System, error) { return System{}, ctx.Err() }
