package emulator

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Point is relative to the displayed screen, (0,0) at its top left.
type Point struct{ X, Y float64 }

func (p Point) valid() bool { return p.X >= 0 && p.X <= 1 && p.Y >= 0 && p.Y <= 1 }

func (d Device) Tap(ctx context.Context, p Point, screen image.Point) error {
	return d.touch(ctx, p, p, screen, 0)
}

func (d Device) Swipe(ctx context.Context, from, to Point, screen image.Point, duration time.Duration) error {
	if duration < 16*time.Millisecond || duration > 5*time.Second {
		return errors.New("滑动时间须为 16 至 5000 毫秒")
	}
	return d.touch(ctx, from, to, screen, duration)
}

func (d Device) touch(ctx context.Context, a, b Point, size image.Point, duration time.Duration) error {
	if !a.valid() || !b.valid() {
		return errors.New("触控坐标应在 0 到 1 之间")
	}
	if d.Platform == IOS {
		return d.iosTouch(ctx, a, b, duration)
	}
	if size.X <= 0 || size.Y <= 0 {
		return errors.New("缺少设备画面尺寸")
	}
	pixel := func(v float64, n int) string { return strconv.Itoa(min(n-1, int(math.Round(v*float64(n))))) }
	args := []string{"shell", "input", "tap", pixel(a.X, size.X), pixel(a.Y, size.Y)}
	if duration > 0 {
		args[2] = "swipe"
		args = append(args, pixel(b.X, size.X), pixel(b.Y, size.Y), strconv.FormatInt(duration.Milliseconds(), 10))
	}
	_, err := d.adb(ctx, args...)
	return err
}

// Type sends literal text, including shell metacharacters and literal %s.
func (d Device) Type(ctx context.Context, text string) error {
	if text == "" || len(text) > 1<<16 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("请输入有效文字（最多 64 KB）")
	}
	ascii := strings.IndexFunc(text, func(r rune) bool { return r < 32 || r > 126 }) < 0
	if d.Platform == IOS {
		return d.iosType(ctx, text, ascii)
	}
	if !ascii {
		_, err := d.clipboard(ctx, &text, true)
		return err
	}
	// adb shell joins argv before parsing it. Quote for the *device* shell.
	for len(text) > 0 {
		n := len(text)
		if i := strings.Index(text, "%s"); i >= 0 {
			n = i + 1
		}
		part := strings.ReplaceAll(text[:n], " ", "%s")
		arg := "'" + strings.ReplaceAll(part, "'", "'\\''") + "'"
		if _, err := d.adb(ctx, "shell", "input", "text", arg); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

func (d Device) Rotate(ctx context.Context, landscape bool) error {
	if d.Platform == IOS {
		orientation := "portrait"
		if landscape {
			orientation = "landscape_left"
		}
		if _, err := d.serve(ctx); err != nil {
			return err
		}
		_, err := run(ctx, 10*time.Second, "", "serve-sim", "rotate", orientation, "-d", d.ID)
		return err
	}
	rotation := "0"
	if landscape {
		rotation = "1"
	}
	_, err := d.adb(ctx, "shell", "wm", "user-rotation", "lock", rotation)
	return err
}

func (d Device) AutoRotate(ctx context.Context) error {
	_, err := d.adb(ctx, "shell", "wm", "user-rotation", "free")
	return err
}

func (d Device) Button(ctx context.Context, name string) error {
	code := map[string]string{"home": "3", "back": "4", "enter": "66", "backspace": "67"}[name]
	if code == "" || d.Platform == IOS && name != "home" {
		return errors.New("不支持这个按键")
	}
	if d.Platform == IOS {
		if _, err := d.serve(ctx); err != nil {
			return err
		}
		_, err := run(ctx, 10*time.Second, "", "serve-sim", "button", name, "-d", d.ID)
		return err
	}
	_, err := d.adb(ctx, "shell", "input", "keyevent", code)
	return err
}

// Install requires the caller to confirm the target and absolute package path first.
func (d Device) Install(ctx context.Context, path string) error {
	if !d.Ready() || d.ID == "" || !filepath.IsAbs(path) {
		return errors.New("请连接设备并选择安装包的完整路径")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if d.Platform == IOS {
		if !info.IsDir() || !strings.EqualFold(filepath.Ext(path), ".app") {
			return errors.New("请选择为模拟器构建的 .app")
		}
		_, err = run(ctx, 2*time.Minute, "", "xcrun", "simctl", "install", d.ID, path)
	} else {
		if !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".apk") {
			return errors.New("请选择 .apk 文件")
		}
		var msg []byte
		msg, err = run(ctx, 2*time.Minute, "", "adb", "-s", d.ID, "install", path)
		if err == nil && !strings.Contains(string(msg), "Success") {
			return fmt.Errorf("安装未成功：%s", strings.TrimSpace(string(msg)))
		}
	}
	return err
}

// Logs returns recent entries, newest last. Never clears the device log.
func (d Device) Logs(ctx context.Context, lines int) (string, error) {
	if !d.Ready() || d.ID == "" || lines < 1 || lines > 1000 {
		return "", errors.New("请连接设备并指定 1 至 1000 行日志")
	}
	var data []byte
	var err error
	if d.Platform == Android {
		data, err = d.adb(ctx, "logcat", "-d", "-v", "threadtime", "-t", strconv.Itoa(lines))
	} else {
		data, err = run(ctx, 20*time.Second, "", "xcrun", "simctl", "spawn", d.ID, "log", "show", "--style", "compact", "--last", "1m")
	}
	if err != nil {
		return "", err
	}
	rows := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	return strings.Join(rows[max(0, len(rows)-lines):], "\n"), nil
}
