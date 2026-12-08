//go:build !darwin && !windows

package awake

func hold() release { return func() {} }
