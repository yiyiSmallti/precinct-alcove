package emulator

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

const (
	hidEnter, hidV, hidPeriod, hidCommand = 40, 25, 55, 227

	// Keys go one at a time. Longer text is pasted instead.
	maxTypedKeys = 1000

	// Xcode 27's Device Hub sets this while it has taken over input. The
	// simulator then silently drops what serve-sim sends.
	deviceHubKey = "com.apple.coredevice.dtuhidd.active"
)

func (d Device) inputBlocked(ctx context.Context) error {
	b, err := run(ctx, 5*time.Second, "", "xcrun", "simctl", "spawn", d.ID, "notifyutil", "-g", deviceHubKey)
	if err == nil && strings.TrimSpace(string(b)) == deviceHubKey+" 1" {
		return errors.New("Xcode 的 Device Hub 正在接管这台模拟器的输入，请退出 Device Hub 后重新连接")
	}
	return ctx.Err()
}

var (
	quoted         = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	escaped        = regexp.MustCompile(`\\(.)`)
	hardwareLayout = regexp.MustCompile(`[@;]hw=([^;]*)`)
)

// keyboards reads the simulator's keyboards. None means iOS's default, US.
func (d Device) keyboards(ctx context.Context) ([]string, error) {
	b, err := run(ctx, 10*time.Second, "", "xcrun", "simctl", "spawn", d.ID, "defaults", "read", "-g", "AppleKeyboards")
	if err != nil {
		if msg := err.Error(); strings.Contains(msg, "Could not find key") || strings.Contains(msg, "does not exist") {
			return nil, nil
		}
		return nil, err
	}
	var entries []string
	for _, m := range quoted.FindAllStringSubmatch(string(b), -1) {
		entries = append(entries, escaped.ReplaceAllString(m[1], "$1"))
	}
	if len(entries) == 0 {
		return nil, errors.New("无法识别模拟器的键盘设置")
	}
	return entries, nil
}

// usKeyboard reports whether key positions type what a US keyboard shows.
func usKeyboard(entries []string) bool {
	for _, entry := range entries {
		m := hardwareLayout.FindStringSubmatch(entry)
		if m == nil || m[1] == "U.S." || m[1] == "Automatic" && strings.HasPrefix(entry, "en_US@sw=QWERTY;") {
			continue
		}
		return false
	}
	return true
}

// pasteKey is the key that types "v", for Command-V.
func pasteKey(entries []string) int {
	for _, entry := range entries {
		if m := hardwareLayout.FindStringSubmatch(entry); m != nil {
			if m[1] == "Dvorak" {
				return hidPeriod
			}
			break
		}
	}
	return hidV
}

func keyPress(usage int, held ...int) (frames []any) {
	key := func(kind string, usage int) { frames = append(frames, map[string]any{"type": kind, "usage": usage}) }
	for _, k := range held {
		key("down", k)
	}
	key("down", usage)
	key("up", usage)
	for _, k := range held {
		key("up", k)
	}
	return frames
}

// iosType sends keys only when the simulator reads them as a US keyboard.
// Any other layout or text goes through its pasteboard.
func (d Device) iosType(ctx context.Context, text string) error {
	endpoint, err := d.serve(ctx)
	if err != nil {
		return err
	}
	if err = d.inputBlocked(ctx); err != nil {
		return err
	}
	h := iosHelperFor(d.ID)
	h.typing.Lock()
	defer h.typing.Unlock()
	layout, layoutErr := d.keyboards(ctx)
	keys := strings.IndexFunc(text, func(r rune) bool { return r > 126 || r < 32 && r != '\n' && r != '\t' }) < 0
	if keys && layoutErr == nil && usKeyboard(layout) && len(text) <= maxTypedKeys {
		// On stdin: other programs can read a process's arguments.
		_, err = run(ctx, time.Minute, text, "serve-sim", "type", "--stdin", "-d", d.ID)
		return err
	}
	// Trailing line breaks stay Return presses, so "text\n" submits a field.
	body := strings.TrimRight(text, "\r\n")
	enters := strings.Count(text[len(body):], "\n")
	var frames []any
	if body = strings.ReplaceAll(body, "\r", ""); body != "" {
		if err = d.stagePasteboard(ctx, body); err != nil {
			return err
		}
		frames = keyPress(pasteKey(layout), hidCommand)
	}
	for range enters {
		frames = append(frames, keyPress(hidEnter)...)
	}
	return sendFrames(ctx, endpoint.WSURL, 6, frames, 16*time.Millisecond)
}

// stagePasteboard puts text on the simulator's pasteboard. Either route can
// report success and leave the old text there, so only a matching read-back
// counts. Xcode 26 and older have no devicectl pasteboard for simulators.
func (d Device) stagePasteboard(ctx context.Context, text string) error {
	for _, route := range [][2][]string{
		{{"devicectl", "device", "pasteboard", "copy", "--device", d.ID, "--timeout", "10", "--quiet"},
			{"devicectl", "device", "pasteboard", "paste", "--device", d.ID, "--timeout", "10", "--quiet"}},
		{{"simctl", "pbcopy", d.ID}, {"simctl", "pbpaste", d.ID}},
	} {
		if _, err := run(ctx, 15*time.Second, text, "xcrun", route[0]...); err != nil {
			continue
		}
		if b, err := run(ctx, 15*time.Second, "", "xcrun", route[1]...); err == nil && string(b) == text {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("无法把文字放进模拟器剪贴板")
}
