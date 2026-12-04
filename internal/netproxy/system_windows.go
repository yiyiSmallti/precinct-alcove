package netproxy

import (
	"context"
	"errors"

	"golang.org/x/sys/windows/registry"
)

func ReadSystem(ctx context.Context) (System, error) {
	if err := ctx.Err(); err != nil {
		return System{}, err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return System{}, nil
	}
	if err != nil {
		return System{}, err
	}
	defer k.Close()
	var readErr error
	str := func(name string) string {
		v, _, err := k.GetStringValue(name)
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			readErr = err
		}
		return v
	}
	num := func(name string) uint64 {
		v, _, err := k.GetIntegerValue(name)
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			readErr = err
		}
		return v
	}
	enabled, server, overrides, pac, auto := num("ProxyEnable"), str("ProxyServer"), str("ProxyOverride"), str("AutoConfigURL"), num("AutoDetect")
	return ParseWinINET(enabled != 0, server, overrides, pac != "" || auto != 0), readErr
}
