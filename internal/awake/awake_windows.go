package awake

import (
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// hold asks Windows to stay awake from a thread of its own, which keeps the
// request until it clears it: the state belongs to the thread that set it.
func hold() release {
	stop := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		setThreadExecutionState.Call(esContinuous | esSystemRequired)
		<-stop
		setThreadExecutionState.Call(esContinuous)
	}()
	return func() { close(stop) }
}
