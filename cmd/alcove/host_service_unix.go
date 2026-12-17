//go:build !windows

package main

import (
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func serviceData() string   { return "" }
func runHostService() error { return errors.New("请使用 alcove --host service install") }

func hostUnit(platform, exe, data string) (string, string, error) {
	if strings.ContainsAny(exe+data, "\r\n\x00") {
		return "", "", errors.New("服务路径不能含换行或空字符")
	}
	switch platform {
	case "darwin":
		return "Library/LaunchAgents/com.precinct.alcove.host.plist", fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.precinct.alcove.host</string>
<key>ProgramArguments</key><array><string>%s</string><string>--host</string><string>--quiet</string></array>
<key>EnvironmentVariables</key><dict><key>ALCOVE_DATA_DIR</key><string>%s</string></dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ThrottleInterval</key><integer>10</integer>
</dict></plist>
`, html.EscapeString(exe), html.EscapeString(data)), nil
	case "linux":
		quote := func(s string) string { return strconv.Quote(strings.ReplaceAll(s, "%", "%%")) }
		return ".config/systemd/user/alcove-host.service", fmt.Sprintf(`[Unit]
Description=Alcove Host
After=network.target
[Service]
Environment=%s
ExecStart=%s --host --quiet
Restart=on-failure
RestartSec=10
UMask=0077
[Install]
WantedBy=default.target
`, quote("ALCOVE_DATA_DIR="+data), quote(strings.ReplaceAll(exe, "$", "$$"))), nil
	}
	return "", "", errors.New("此平台不支持宿主服务")
}

func installHostService(exe string, dry bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	data, err := paths.DataDir()
	if err != nil {
		return err
	}
	name, body, err := hostUnit(runtime.GOOS, exe, data)
	if err != nil {
		return err
	}
	path := filepath.Join(home, name)
	if dry {
		fmt.Println(path)
		fmt.Print(body)
		return nil
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// Never replace a customized unit.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		if b, e := os.ReadFile(path); e != nil || string(b) != body {
			return fmt.Errorf("保留已有服务配置，请检查 %s", path)
		}
	} else if err != nil {
		return err
	} else {
		_, err = f.WriteString(body)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	run := func(bin string, args ...string) error {
		c := exec.Command(bin, args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		return c.Run()
	}
	if runtime.GOOS == "darwin" {
		return run("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), path)
	}
	if err = run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "--user", "enable", "--now", filepath.Base(path))
}
