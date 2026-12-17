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

// serviceData is the data directory of the installed service, "" without one.
func serviceData() string {
	path, err := hostUnitPath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return unitData(runtime.GOOS, string(b))
}

// unitData reads back the ALCOVE_DATA_DIR hostUnit wrote.
func unitData(platform, body string) string {
	if platform == "darwin" {
		_, s, _ := strings.Cut(body, "<key>ALCOVE_DATA_DIR</key><string>")
		s, _, _ = strings.Cut(s, "</string>")
		return html.UnescapeString(s)
	}
	for line := range strings.Lines(body) {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), "Environment="); ok {
			if s, err := strconv.Unquote(s); err == nil {
				if s, ok = strings.CutPrefix(s, "ALCOVE_DATA_DIR="); ok {
					return strings.ReplaceAll(s, "%%", "%")
				}
			}
		}
	}
	return ""
}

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
Restart=always
RestartSec=10
UMask=0077
[Install]
WantedBy=default.target
`, quote("ALCOVE_DATA_DIR="+data), quote(strings.ReplaceAll(exe, "$", "$$"))), nil
	}
	return "", "", errors.New("此平台不支持宿主服务")
}

func hostUnitPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	name, _, err := hostUnit(runtime.GOOS, "", "")
	return filepath.Join(home, name), err
}

// runManager runs launchctl or systemctl; tests replace it.
var runManager = func(bin string, args ...string) (string, error) {
	out, err := exec.Command(bin, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("%s %s：%w\n%s", bin, strings.Join(args, " "), err, text)
	}
	return text, nil
}

func launchTarget() string { return fmt.Sprintf("gui/%d/com.precinct.alcove.host", os.Getuid()) }

const systemdUnit = "alcove-host.service"

func installHostService(exe string, dry bool) error {
	data, err := paths.DataDir()
	if err != nil {
		return err
	}
	_, body, err := hostUnit(runtime.GOOS, exe, data)
	if err != nil {
		return err
	}
	path, err := hostUnitPath()
	if err != nil {
		return err
	}
	if dry {
		fmt.Println(path)
		fmt.Print(body)
		return nil
	}
	have, _ := os.ReadFile(path)
	if err = checkServiceData(data, string(have) == body); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// Never replace a customized unit.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		if b, e := os.ReadFile(path); e != nil || string(b) != body {
			return fmt.Errorf("已有不同的服务配置 %s。先检查它，或执行 alcove --host service uninstall --yes 后重装", path)
		}
	} else if err != nil {
		return err
	} else {
		_, err = f.WriteString(body)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" {
		if _, err = runManager("launchctl", "print", launchTarget()); err != nil {
			if _, err = runManager("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), path); err != nil {
				return err
			}
		}
		fmt.Printf("已安装 %s\n", path)
		return nil
	}
	if _, err = runManager("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if _, err = runManager("systemctl", "--user", "enable", "--now", systemdUnit); err != nil {
		return err
	}
	fmt.Printf("已安装 %s\n", path)
	// Without lingering systemd ends the user's services at logout.
	if out, err := runManager("loginctl", "show-user", strconv.Itoa(os.Getuid()), "--property=Linger", "--value"); err != nil || out != "yes" {
		fmt.Println("退出登录后服务会停止。要让它一直运行，请执行 loginctl enable-linger")
	}
	return nil
}

// hostServiceState reports whether the service is installed, and what its
// manager says about it.
func hostServiceState() (bool, string) {
	path, err := hostUnitPath()
	if err != nil {
		return false, ""
	}
	if _, err = os.Stat(path); err != nil {
		return false, ""
	}
	if runtime.GOOS == "darwin" {
		out, err := runManager("launchctl", "print", launchTarget())
		if err != nil {
			return true, "没有加载"
		}
		if strings.Contains(out, "state = running") {
			return true, "正在运行"
		}
		return true, "已加载，没有在运行"
	}
	if out, err := runManager("systemctl", "--user", "is-active", systemdUnit); err == nil && out == "active" {
		return true, "正在运行"
	}
	return true, "没有在运行"
}

// uninstallHostService stops the service and removes its unit; the host's
// data stays.
func uninstallHostService() error {
	path, err := hostUnitPath()
	if err != nil {
		return err
	}
	if _, err = os.Stat(path); err != nil {
		return errors.New("没有安装后台服务")
	}
	if runtime.GOOS == "darwin" {
		if _, err = runManager("launchctl", "print", launchTarget()); err == nil {
			if _, err = runManager("launchctl", "bootout", launchTarget()); err != nil {
				return err
			}
		}
		return os.Remove(path)
	}
	if _, err = runManager("systemctl", "--user", "disable", "--now", systemdUnit); err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	_, err = runManager("systemctl", "--user", "daemon-reload")
	return err
}
