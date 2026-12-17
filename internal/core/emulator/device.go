// Package emulator controls local iOS simulators and adb devices. Use List,
// Boot if needed, then Stream and the same Device's input methods. Cancel
// the stream context to detach without shutting down the device.
package emulator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Platform string

const (
	IOS     Platform = "iOS"
	Android Platform = "Android"
)

// Device identifies one target. Commands never fall back to a default device.
type Device struct {
	Platform                 Platform
	ID, Name, Runtime, State string
	AVD                      string
}

func (d Device) Ready() bool {
	return d.Platform == IOS && d.State == "Booted" || d.Platform == Android && d.State == "device"
}
func (d Device) CanBoot() bool {
	return d.Platform == IOS && d.State == "Shutdown" || d.Platform == Android && d.State == "Shutdown" && d.AVD != ""
}

func tool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	var dirs []string
	if name == "adb" || name == "emulator" {
		sub := "platform-tools"
		if name == "emulator" {
			sub = name
		}
		for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Library", "Android", "sdk"), filepath.Join(home, "Android", "Sdk"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Android", "Sdk")} {
			if filepath.IsAbs(root) {
				dirs = append(dirs, filepath.Join(root, sub))
			}
		}
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	for _, dir := range dirs {
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path
		}
	}
	return ""
}

func command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, bin, args...)
	c.WaitDelay = time.Second
	configure(c)
	if runtime.GOOS == "darwin" {
		c.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8", "PATH="+os.Getenv("PATH")+":/opt/homebrew/bin:/usr/local/bin")
	}
	return c
}

// Bound memory even when a device or a helper misbehaves.
type output struct {
	buf   bytes.Buffer
	limit int
}

func (o *output) Write(b []byte) (int, error) {
	n := min(len(b), o.limit-o.buf.Len())
	o.buf.Write(b[:n])
	return len(b), nil
}
func run(ctx context.Context, timeout time.Duration, input, name string, args ...string) ([]byte, error) {
	bin := tool(name)
	if bin == "" {
		switch name {
		case "adb":
			return nil, errors.New("找不到 adb，请安装 Android SDK 平台工具并设置 ANDROID_HOME")
		case "serve-sim":
			return nil, errors.New("iOS 操控需要安装 serve-sim 并加入 PATH")
		default:
			return nil, fmt.Errorf("找不到 %s", name)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := command(ctx, bin, args...)
	out, detail := &output{limit: 32 << 20}, &output{limit: 2048}
	c.Stdout, c.Stderr = out, detail
	c.Stdin = strings.NewReader(input)
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(detail.buf.String())
		if msg == "" && out.buf.Len() < 2048 {
			msg = strings.TrimSpace(out.buf.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s：%s", name, msg)
	}
	if out.buf.Len() >= out.limit {
		return nil, errors.New("设备输出过大")
	}
	return out.buf.Bytes(), nil
}

func (d Device) adb(ctx context.Context, args ...string) ([]byte, error) {
	if d.Platform != Android || !d.Ready() || d.ID == "" {
		return nil, errors.New("Android 设备未连接或未授权")
	}
	return run(ctx, 15*time.Second, "", "adb", append([]string{"-s", d.ID}, args...)...)
}

func List(ctx context.Context, p Platform) ([]Device, error) {
	switch p {
	case IOS:
		if runtime.GOOS != "darwin" {
			return nil, errors.New("iOS 模拟器需要 macOS 和 Xcode")
		}
		raw, err := run(ctx, 15*time.Second, "", "xcrun", "simctl", "list", "devices", "-j")
		if err != nil {
			return nil, fmt.Errorf("请检查 Xcode 和模拟器运行环境：%w", err)
		}
		return simulators(raw)
	case Android:
		devices, err := connected(ctx)
		if err != nil || tool("emulator") == "" {
			return devices, err
		}
		avds, err := run(ctx, 10*time.Second, "", "emulator", "-list-avds")
		if err != nil {
			return devices, err
		}
		live := map[string]bool{}
		for _, d := range devices {
			live[d.AVD] = true
		}
		for _, name := range strings.Fields(string(avds)) {
			if !live[name] {
				devices = append(devices, Device{Platform: Android, Name: name, ID: "avd:" + name, AVD: name, State: "Shutdown"})
			}
		}
		return devices, nil
	}
	return nil, errors.New("未知设备平台")
}

func simulators(data []byte) ([]Device, error) {
	var list struct {
		Devices map[string][]struct {
			UDID, Name, State, AvailabilityError string
			IsAvailable                          *bool
		}
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	var devices []Device
	for key, rows := range list.Devices {
		version, ok := strings.CutPrefix(key, "com.apple.CoreSimulator.SimRuntime.iOS-")
		if !ok {
			continue
		}
		for _, row := range rows {
			if row.UDID == "" || row.AvailabilityError != "" || row.IsAvailable != nil && !*row.IsAvailable {
				continue
			}
			devices = append(devices, Device{Platform: IOS, ID: row.UDID, Name: row.Name, State: row.State, Runtime: strings.ReplaceAll(version, "-", ".")})
		}
	}
	sort.Slice(devices, func(i, j int) bool {
		a, b := devices[i], devices[j]
		if a.Ready() != b.Ready() {
			return a.Ready()
		}
		if a.Runtime != b.Runtime {
			return a.Runtime > b.Runtime
		}
		return a.Name < b.Name
	})
	return devices, nil
}

func connected(ctx context.Context) ([]Device, error) {
	raw, err := run(ctx, 12*time.Second, "", "adb", "devices", "-l")
	if err != nil {
		return nil, err
	}
	var devices []Device
	for line := range strings.SplitSeq(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == "*" || strings.HasPrefix(line, "List of devices") {
			continue
		}
		d := Device{Platform: Android, ID: f[0], Name: f[0], State: f[1]}
		for _, field := range f[2:] {
			if model, ok := strings.CutPrefix(field, "model:"); ok {
				d.Name = strings.ReplaceAll(model, "_", " ")
			}
		}
		if d.Ready() && strings.HasPrefix(d.ID, "emulator-") {
			if b, e := d.adb(ctx, "emu", "avd", "name"); e == nil {
				name, _, _ := strings.Cut(string(b), "\n")
				if name = strings.TrimSpace(name); name != "" && name != "OK" && !strings.HasPrefix(name, "KO") {
					d.Name, d.AVD = name, name
				}
			}
		}
		devices = append(devices, d)
	}
	return devices, nil
}

// Boot returns the live device, including its actual adb serial for a cold AVD.
func (d Device) Boot(ctx context.Context) (Device, error) {
	if d.Ready() {
		return d, nil
	}
	if !d.CanBoot() || d.ID == "" {
		return Device{}, errors.New("请检查设备连接，并在设备上允许 USB 调试")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if d.Platform == IOS {
		if _, err := run(ctx, 2*time.Minute, "", "xcrun", "simctl", "bootstatus", d.ID, "-b"); err != nil {
			return Device{}, err
		}
		d.State = "Booted"
		return d, nil
	}
	bin := tool("emulator")
	if bin == "" {
		return Device{}, errors.New("请安装 Android Emulator")
	}
	// The user owns the AVD after launch. Closing the panel only detaches.
	c := exec.Command(bin, "-avd", d.AVD, "-no-window")
	configure(c)
	if err := c.Start(); err != nil {
		return Device{}, err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	for {
		select {
		case <-ctx.Done():
			return Device{}, ctx.Err()
		case err := <-exited:
			if err != nil {
				return Device{}, fmt.Errorf("模拟器启动失败：%w", err)
			}
			exited = nil
		case <-time.After(time.Second):
			devices, _ := connected(ctx)
			for _, live := range devices {
				if live.AVD == d.AVD {
					b, err := live.adb(ctx, "shell", "getprop", "sys.boot_completed")
					if err == nil && strings.TrimSpace(string(b)) == "1" {
						return live, nil
					}
				}
			}
		}
	}
}
