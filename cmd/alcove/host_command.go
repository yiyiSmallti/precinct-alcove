package main

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

const hostUsage = "用法：alcove --host [status | pair | revoke <设备 ID> --yes | service install [--dry-run] | update <新可执行文件> <SHA256> --yes]"

func hostCommand(args []string) error {
	args = args[slices.Index(args, "--host")+1:]
	parent := context.Background()
	if len(args) == 0 {
		return runHost(parent, false, false)
	}
	if len(args) == 1 {
		switch args[0] {
		case "--managed":
			return runHost(parent, true, true)
		case "--quiet":
			return runHost(parent, true, false)
		case "--service":
			return runHostService()
		case "--help", "help":
			fmt.Println(hostUsage)
			return nil
		}
	}
	if args[0] == "service" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New(hostUsage)
	}
	if args[0] == "install" || args[0] == "update" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if args[0] == "install" && (len(args) == 1 || len(args) == 2 && args[1] == "--dry-run") {
			return installHostService(exe, len(args) == 2)
		}
		if args[0] == "update" && len(args) == 4 && args[3] == "--yes" {
			return updateHost(exe, args[1], args[2])
		}
		return errors.New(hostUsage)
	}
	data, err := hostCommandData()
	if err != nil {
		return err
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

// Stage a verified replacement beside the executable. Never restart a host
// with work in flight. The previous executable remains available for rollback.
func updateHost(exe, src, want string) error {
	if hash, err := hex.DecodeString(want); err != nil || len(hash) != sha256.Size {
		return errors.New("请输入新可执行文件的 SHA256")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(exe), ".alcove-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), in)
	if err != nil {
		return err
	}
	if n == 0 || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return errors.New("SHA256 校验失败，保留原版本")
	}
	if err = f.Chmod(0755); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = checkHostBuild(f.Name()); err != nil {
		return err
	}
	return replaceHost(exe, f.Name())
}

func replaceHost(exe, stage string) error {
	backup := fmt.Sprintf("%s.bak-%d", exe, time.Now().UnixNano())
	if err := os.Rename(exe, backup); err != nil {
		return err
	}
	if err := os.Rename(stage, exe); err != nil {
		return errors.Join(err, os.Rename(backup, exe))
	}
	fmt.Printf("已更新，下次启动生效。原文件备份在 %s\n", backup)
	return nil
}

// A checksum for the release archive is not a checksum for an executable.
// Reject an archive, unrelated program or wrong platform before replacement.
func checkHostBuild(path string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "github.com/yiyiSmallti/precinct-alcove/cmd/alcove" {
		return errors.New("请选择解压后的 Alcove 可执行文件")
	}
	settings := map[string]string{}
	for _, kv := range info.Settings {
		settings[kv.Key] = kv.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return fmt.Errorf("当前主机需要 %s-%s 版本", runtime.GOOS, runtime.GOARCH)
	}
	return nil
}
