package emulator

import (
	"context"
	"errors"
	"fmt"
	"image"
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

// Tap touches a point of the picture. frame is that picture's size, which
// may be smaller than the device's screen. Zero means the whole screen.
func (d Device) Tap(ctx context.Context, p Point, frame image.Point) error {
	return d.touch(ctx, p, p, frame, 0)
}

func (d Device) Swipe(ctx context.Context, from, to Point, frame image.Point, duration time.Duration) error {
	if duration < 16*time.Millisecond || duration > 5*time.Second {
		return errors.New("滑动时间须为 16 至 5000 毫秒")
	}
	return d.touch(ctx, from, to, frame, duration)
}

func (d Device) touch(ctx context.Context, a, b Point, frame image.Point, duration time.Duration) error {
	if !a.valid() || !b.valid() {
		return errors.New("触控坐标应在 0 到 1 之间")
	}
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
	if d.Platform == IOS {
		return d.iosTouch(ctx, a, b, duration)
	}
	size, err := d.inputSize(ctx, frame)
	if err != nil {
		return err
	}
	x, y, inside := devicePixel(a, frame, size)
	if !inside {
		return errors.New("请在设备画面内操作")
	}
	args := []string{"shell", "input", "tap", strconv.Itoa(x), strconv.Itoa(y)}
	if duration > 0 {
		x, y, _ = devicePixel(b, frame, size)
		args[2] = "swipe"
		args = append(args, strconv.Itoa(x), strconv.Itoa(y), strconv.FormatInt(duration.Milliseconds(), 10))
	}
	_, err = d.adb(ctx, args...)
	return err
}

// Type sends literal text, including shell metacharacters and literal %s.
func (d Device) Type(ctx context.Context, text string) error {
	if text == "" || len(text) > 1<<16 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("请输入有效文字（最多 64 KB）")
	}
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
	if d.Platform == IOS {
		return d.iosType(ctx, text)
	}
	if strings.IndexFunc(text, func(r rune) bool { return r < 32 || r > 126 }) >= 0 {
		_, err := d.clipboard(ctx, &text, true)
		return err
	}
	// The script goes to the device's shell on stdin: other programs on this
	// computer can read adb's arguments. "input" must not eat the rest of it.
	var script strings.Builder
	for len(text) > 0 {
		n := len(text)
		if i := strings.Index(text, "%s"); i >= 0 {
			n = i + 1
		}
		part := strings.ReplaceAll(text[:n], " ", "%s")
		script.WriteString("input text '" + strings.ReplaceAll(part, "'", "'\\''") + "' </dev/null || exit 1\n")
		text = text[n:]
	}
	script.WriteString("exit 0\n")
	_, err = run(ctx, time.Minute, script.String(), "adb", d.target("shell", "sh")...)
	return err
}

func (d Device) Rotate(ctx context.Context, landscape bool) error {
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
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
	_, err = d.adb(ctx, "shell", "wm", "user-rotation", "lock", rotation)
	return err
}

func (d Device) AutoRotate(ctx context.Context) error {
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
	_, err = d.adb(ctx, "shell", "wm", "user-rotation", "free")
	return err
}

func (d Device) Button(ctx context.Context, name string) error {
	code := map[string]string{"home": "3", "back": "4", "enter": "66", "backspace": "67"}[name]
	if code == "" || d.Platform == IOS && name != "home" {
		return errors.New("不支持这个按键")
	}
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
	if d.Platform == IOS {
		if _, err := d.serve(ctx); err != nil {
			return err
		}
		_, err := run(ctx, 10*time.Second, "", "serve-sim", "button", name, "-d", d.ID)
		return err
	}
	_, err = d.adb(ctx, "shell", "input", "keyevent", code)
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
	if d, err = d.pin(ctx); err != nil {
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
		msg, err = run(ctx, 2*time.Minute, "", "adb", d.target("install", path)...)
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
	d, err := d.pin(ctx)
	if err != nil {
		return "", err
	}
	var data []byte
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
