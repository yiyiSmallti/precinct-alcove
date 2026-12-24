package sandbox

import "errors"

// Task describes an Index process, distinct from a card sandbox. It has
// a private state directory and no persistent per-bot writable home.
type Task struct {
	Executable, Dir, Home, Bridge string
	Args, Reads                   []string
}

func CheckTaskSandbox() error {
	if platformKind() == "none" {
		return errors.New("本机无法创建任务沙盒，已停止。请使用 macOS 或支持 bubblewrap 的 Linux")
	}
	return nil
}
