package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// Before MyGo's singleton check and PATH discovery: this is a child of
// the window, inheriting its desktop PATH, but owns a different lock.
func terminalDaemonMain() bool {
	if len(os.Args) != 4 || os.Args[1] != termdaemon.Flag {
		return false
	}
	data := os.Args[2]
	unlock, err := lockHost(filepath.Join(data, "terminal-daemon"))
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	if err := termdaemon.Serve(data, os.Args[3]); err != nil {
		log.Fatal(err)
	}
	return true
}

// MyGo clears its relaunch flag when OnBeforeQuit defers a decision.
// Preserve the requested action through the asynchronous quit dialog.
type desktopUpdater struct {
	update.MyGo
	restarting atomic.Bool
}

func (u *desktopUpdater) Relaunch() {
	u.restarting.Store(true)
	u.MyGo.Relaunch()
}

func quitOptions(running, terms int) mygo.MessageOptions {
	detail := "退出 Alcove 后，终端和其中的任务会继续运行。下次打开时自动接回画面和滚动记录。"
	if running > terms {
		detail = fmt.Sprintf("其中 %d 个任务需要 Alcove 运行。选择继续会收起窗口，Alcove 将留在后台。", running-terms)
	}
	return mygo.MessageOptions{
		Type: mygo.MessageWarning, Title: "退出 Alcove",
		Message: fmt.Sprintf("还有 %d 个任务在运行，如何处理？", running), Detail: detail,
		Buttons:       []string{"继续在后台跑", "全部结束", "取消"},
		DefaultButton: 0, CancelButton: 2, DestructiveButtons: []int{1},
	}
}
