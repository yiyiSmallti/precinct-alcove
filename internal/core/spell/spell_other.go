//go:build !darwin && !windows

package spell

import "errors"

// Open returns the system's spell checker.
func Open() (System, error) { return nil, errors.New("这个系统没有可用的拼写检查") }
