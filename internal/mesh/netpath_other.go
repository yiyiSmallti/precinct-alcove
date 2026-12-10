//go:build !darwin && !linux && !windows

package mesh

import "errors"

func defaultRouteIndexes() []int { return nil }

func bindToInterface(uintptr, string, int, string) error {
	return errors.New("binding to an interface is not supported here")
}
