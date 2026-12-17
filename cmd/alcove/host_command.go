package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

const hostUsage = `用法：alcove --host [子命令]
  （无子命令）                       在前台运行宿主，启动时打印配对码
  status                             查看运行状态和已配对设备
  pair                               生成十分钟内有效的配对码
  revoke <设备 ID> --yes             撤销一台设备的配对
  stop [--dry-run | --force] --yes   停止宿主；有任务在运行时需要 --force
  update [--yes]                     查看或安装最新的 Linux 宿主包
  update <新可执行文件> <SHA256> --yes
                                     用本机文件替换程序
  service install [--dry-run]        安装成开机自启的后台服务
  service status                     查看后台服务
  service uninstall --yes            停止并移除后台服务，保留数据`

func hostCommand(args []string) error {
	args = args[slices.Index(args, "--host")+1:]
	parent := context.Background()
	if len(args) == 0 {
		return startHost(parent, false, false)
	}
	if len(args) == 1 {
		switch args[0] {
		case "--managed":
			return startHost(parent, true, true)
		case "--quiet":
			return startHost(parent, true, false)
		case "--service":
			return runHostService()
		case "--help", "-h", "help":
			fmt.Println(hostUsage)
			if runtime.GOOS == "windows" {
				fmt.Println("\n在 Windows 终端里请用 Alcove.exe 同目录的 alcove-host.cmd 代替 alcove --host，它会等命令结束")
			}
			return nil
		}
	}
	switch args[0] {
	case "service":
		return hostServiceCommand(args[1:])
	case "update":
		return hostUpdateCommand(parent, args[1:])
	}
	data, err := hostCommandData()
	if err != nil {
		return err
	}
	if args[0] == "stop" {
		action, yes := "stop", false
		for _, a := range args[1:] {
			switch a {
			case "--yes":
				yes = true
			case "--force":
				action = "stop-force"
			case "--dry-run":
				action, yes = "stop-check", true
			default:
				return errors.New(hostUsage)
			}
		}
		if !yes {
			return errors.New("停止宿主会断开所有设备，加 --yes 确认")
		}
		if err = stopHost(parent, data, action); err != nil {
			return err
		}
		if action == "stop-check" {
			fmt.Println("没有任务在运行，可以停止")
		} else if installed, _ := hostServiceState(); installed {
			fmt.Println("已停止。后台服务会重新启动它，要停用请执行 alcove --host service uninstall --yes")
		} else {
			fmt.Println("已停止")
		}
		return nil
	}
	timeout := 10 * time.Second
	if args[0] == "attach" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if args[0] == "attach" && len(args) == 1 {
		return app.BridgeHost(ctx, data, os.Stdin, os.Stdout)
	}
	peer := ""
	switch {
	case len(args) == 1 && (args[0] == "status" || args[0] == "pair"):
	case args[0] == "revoke" && len(args) == 3 && args[2] == "--yes":
		peer = args[1]
	default:
		return errors.New(hostUsage)
	}
	result, err := app.HostControl(ctx, data, args[0], peer)
	if err != nil {
		return err
	}
	fmt.Println(strings.TrimSpace(result))
	return nil
}

// startHost runs the host. Started over ssh or by systemd it has a bare PATH:
// take the login shell's, where the user's command line tools are (main did
// on macOS).
func startHost(ctx context.Context, quiet, managed bool) error {
	if runtime.GOOS == "linux" {
		if err := agents.RestoreDesktopPATH(); err != nil {
			log.Printf("setting the login PATH: %v", err)
		}
	}
	return runHost(ctx, quiet, managed)
}

func hostServiceCommand(args []string) error {
	switch {
	case slices.Equal(args, []string{"install"}), slices.Equal(args, []string{"install", "--dry-run"}):
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if err = installHostService(exe, len(args) == 2); err != nil || len(args) == 2 {
			return err
		}
		data := serviceData()
		fmt.Println("正在启动宿主…")
		if err = awaitHost(context.Background(), data, time.Minute); err != nil {
			return err
		}
		fmt.Println("宿主已启动，数据目录 " + data)
		return nil
	case slices.Equal(args, []string{"status"}):
		installed, state := hostServiceState()
		if !installed {
			return errors.New("没有安装后台服务")
		}
		fmt.Println("已安装 · " + state)
		return nil
	case slices.Equal(args, []string{"uninstall", "--yes"}):
		if err := uninstallHostService(); err != nil {
			return err
		}
		fmt.Println("已停止并移除后台服务，宿主的数据还在")
		return nil
	case slices.Equal(args, []string{"uninstall"}):
		return errors.New("移除服务会中断正在运行的任务，加 --yes 确认")
	}
	return errors.New(hostUsage)
}

func hostUpdateCommand(parent context.Context, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if len(args) == 3 && args[2] == "--yes" {
		return updateHost(exe, args[0], args[1])
	}
	if len(args) == 0 || slices.Equal(args, []string{"--yes"}) {
		ctx, stop := signal.NotifyContext(parent, os.Interrupt)
		defer stop()
		return updateFromRelease(ctx, exe, len(args) == 1)
	}
	return errors.New(hostUsage)
}

func hostCommandData() (string, error) {
	data, err := paths.DataDir()
	if err != nil {
		return "", err
	}
	if _, ok := hostEndpointExists(data); !ok && os.Getenv("ALCOVE_DATA_DIR") == "" {
		if other := serviceData(); other != "" {
			return other, nil
		}
	}
	return data, nil
}
