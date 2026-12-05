//go:build race

package shell

// raceEnabled 为真时，耗时的压力复现（TestCex_TaskTitleLostByUnorderedIndexWrites）会超出
// go test 默认的 10 分钟超时，在 -race 下跳过；普通 go test 中完整运行。
const raceEnabled = true
