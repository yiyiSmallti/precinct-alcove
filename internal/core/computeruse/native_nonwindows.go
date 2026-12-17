//go:build !windows

package computeruse

import "context"

func runNative(ctx context.Context, q Request, raw []byte) (Result, error) {
	cmd, err := command(ctx, raw)
	if err != nil {
		return Result{}, err
	}
	return readResult(ctx, cmd)
}
