package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/egoist/mygo"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// Before MyGo's singleton check and PATH discovery: this is a child of
// the window, inheriting its desktop PATH, but owns a different lock.
func terminalDaemonMain() bool {
	if len(os.Args) != 4 || os.Args[1] != termdaemon.Flag && os.Args[1] != termdaemon.TaskFlag {
		return false
	}
	data := os.Args[2]
	unlock, err := lockHost(filepath.Join(data, "terminal-daemon"))
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	var owner termdaemon.TaskOwner
	if os.Args[1] == termdaemon.TaskFlag {
		owner = &alrt.TaskOwner{}
	} else {
		// Programs inherit this process's environment, and a window of a
		// later start names only the variables of its own to leave out.
		for _, k := range termsess.Dropped(os.Environ()) {
			os.Unsetenv(k)
		}
	}
	if err := termdaemon.ServeWith(data, os.Args[3], owner); err != nil {
		log.Fatal(err)
	}
	return true
}

// MyGo clears its relaunch flag when OnBeforeQuit defers a decision.
// Preserve the requested action through the asynchronous quit dialog.
type desktopUpdater struct {
	update.MyGo
	restarting atomic.Bool
	request    func()
}

func (u *desktopUpdater) Relaunch() {
	if u.request != nil {
		u.request()
		return
	}
	u.relaunchNow()
}

// relaunchNow starts MyGo's staged-update helper after the app has finished
// its own confirmation and teardown. Calling MyGo.Relaunch before that work
// is complete leaves a helper waiting for an app that is still asking what to
// do with running tasks.
func (u *desktopUpdater) relaunchNow() {
	u.restarting.Store(true)
	u.MyGo.Relaunch()
}

func taskDaemon(data string) *termdaemon.Manager {
	return &termdaemon.Manager{Data: filepath.Join(data, "tasks-owner"), Version: Version, Tasks: true}
}

func quitOptions(running, local int) mygo.MessageOptions {
	detail := "退出 Alcove 后，任务和终端会继续运行。下次打开时自动接回。"
	if local > 0 {
		detail = fmt.Sprintf("其中 %d 个任务需要 Alcove 运行。选择继续会收起窗口，Alcove 将留在后台。", local)
	}
	return mygo.MessageOptions{
		Type: mygo.MessageWarning, Title: "退出 Alcove",
		Message: fmt.Sprintf("还有 %d 个任务在运行，如何处理？", running), Detail: detail,
		Buttons:       []string{"继续在后台跑", "全部结束", "取消"},
		DefaultButton: 0, CancelButton: 2, DestructiveButtons: []int{1},
	}
}

func updateQuitOptions(running, local int) mygo.MessageOptions {
	detail := "更新需要重启 Alcove。当前任务会先结束，任务记录会保存，更新后可以继续。"
	if local > 0 {
		detail = fmt.Sprintf("其中 %d 个任务需要 Alcove 运行。更新会先结束这些任务，任务记录会保存，更新后可以继续。", local)
	}
	return mygo.MessageOptions{
		Type: mygo.MessageWarning, Title: "更新 Alcove",
		Message: fmt.Sprintf("还有 %d 个任务在运行，需要先结束任务才能更新。", running), Detail: detail,
		Buttons: []string{"结束任务并更新", "取消更新"}, DefaultButton: 1, CancelButton: 1,
		DestructiveButtons: []int{0},
	}
}

// Local teardown sets Shell.quitting permanently. Do it only after the
// independent owner has acknowledged shutdown and gone away.
func endBeforeQuit(stop func() error, finish func()) error {
	if err := stop(); err != nil {
		return err
	}
	finish()
	return nil
}
