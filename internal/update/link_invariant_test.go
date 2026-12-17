package update

import (
	_ "unsafe" // go:linkname：直接调用 mygo 的真实实现（不复制算法）
)

// mygoCompare 是 mygo 判定“是否更新”的版本比较（internal/update/update.go:115）。
//
//go:linkname mygoCompare github.com/egoist/mygo/internal/update.Compare
func mygoCompare(a, b string) int
