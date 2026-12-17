//go:build !darwin && !linux && !windows

package ports

import "context"

func scanPlatform(context.Context, ScanRequest) platformListeningScan {
	return platformListeningScan{unavailable: "当前系统不支持扫描端口"}
}
