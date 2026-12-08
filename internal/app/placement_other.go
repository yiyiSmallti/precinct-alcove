//go:build !darwin && !linux

package app

func devicePower() string   { return "unknown" }
func deviceLoad() float64   { return 0 }
func freeDisk(string) int64 { return 0 }
