package ports

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

const killScanTimeout = 15 * time.Second

var (
	killScan      = Scan
	killTerminate = terminateProcess
	selfPID       = os.Getpid
)

// Kill stops the process listening on req.Port after a fresh scan confirms
// it is still a workspace-owned local process. It never stops Alcove itself.
func Kill(req KillRequest) error {
	if req.PID <= 0 || req.Port < 1 || req.Port > 65535 {
		return errors.New("进程或端口无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), killScanTimeout)
	defer cancel()
	result := killScan(ctx, ScanRequest{
		Targets:         req.Targets,
		Advertised:      req.Advertised,
		RequireMetadata: true,
	})
	if result.UnavailableReason != "" {
		return errors.New("无法确认端口占用：" + result.UnavailableReason)
	}
	var found *Port
	for i := range result.Ports {
		candidate := &result.Ports[i]
		if candidate.PID == req.PID && candidate.Port == req.Port {
			found = candidate
			break
		}
	}
	if found == nil {
		return errors.New("这个端口已经不再监听")
	}
	if found.Kind != KindWorkspace {
		return errors.New("只能结束工作区里的本地进程")
	}
	if found.PID <= 0 {
		return errors.New("不知道占用端口的是哪个进程")
	}
	if found.PID == selfPID() || found.PID == req.HostPID {
		return errors.New("不能结束 Alcove 自己")
	}
	if err := killTerminate(found.PID); err != nil {
		return fmt.Errorf("结束进程失败：%w", err)
	}
	return nil
}
