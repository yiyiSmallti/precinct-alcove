package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// ownDataHint is the command that gives the service data of its own.
func ownDataHint() string {
	exe, err := os.Executable()
	if err != nil {
		exe = "alcove"
	}
	return fmt.Sprintf("请给后台服务单独的数据目录再安装，例如：\n  ALCOVE_DATA_DIR=\"$HOME/.alcove-service\" '%s' --host service install", exe)
}

// hostSecrets keeps a host's secrets as files: there is no credential store
// to unlock without a desktop session.
func hostSecrets(l paths.Layout) credentials.FileSecrets {
	return credentials.FileSecrets{Dir: filepath.Join(l.HostState(), "secrets")}
}

// checkServiceData refuses a data directory the service could not start on,
// where its manager would restart it for ever. installed: the same service is
// there already and may be the one using it.
func checkServiceData(data string, installed bool) error {
	unlock, err := lockHost(data)
	if errors.Is(err, errHostRunning) {
		if _, ok := hostEndpointExists(data); ok && installed {
			return nil
		}
		return fmt.Errorf("另一个 Alcove（窗口或 --host）正在用数据目录 %s。%s", data, ownDataHint())
	}
	if err != nil {
		return err
	}
	unlock()
	l := paths.Layout{Root: data}
	if err = identity.CheckKey(l.Identity(), l.DeviceKey(), hostSecrets(l)); err != nil {
		return fmt.Errorf("数据目录 %s 是 Alcove 窗口用过的，密钥在系统钥匙串里，后台服务读不到（%v）。%s", data, err, ownDataHint())
	}
	return nil
}

// awaitHost waits until the host on data answers.
func awaitHost(ctx context.Context, data string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		ask, done := context.WithTimeout(ctx, 5*time.Second)
		_, err := app.HostControl(ask, data, "status", "")
		done()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("服务已安装，但宿主没有启动起来（%v）。原因见日志 %s。不再需要它时执行 alcove --host service uninstall --yes", err, paths.Layout{Root: data}.Logs())
		case <-time.After(300 * time.Millisecond):
		}
	}
}
