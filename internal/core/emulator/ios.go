package emulator

import (
	"context"
	"encoding/json"
	"errors"

	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

type iosSession struct {
	Device, WSURL, StreamURL string
}

// simctl has no touch injection. Ask the locally installed serve-sim for
// this UDID only. It reuses an existing helper and exits on simulator shutdown.
func (d Device) serve(ctx context.Context) (iosSession, error) {
	if !d.Ready() || d.ID == "" || d.Platform != IOS {
		return iosSession{}, errors.New("请先启动 iOS 模拟器")
	}
	b, err := run(ctx, 35*time.Second, "", "serve-sim", "--detach", "-q", d.ID)
	if err != nil {
		return iosSession{}, err
	}
	var info iosSession
	if json.Unmarshal(b, &info) != nil || info.Device != d.ID {
		return iosSession{}, errors.New("serve-sim 返回的设备与选择不符")
	}
	u, err := url.Parse(info.WSURL)
	if err != nil || u.Scheme != "ws" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil {
		return iosSession{}, errors.New("serve-sim 未提供本机输入端口")
	}
	return info, nil
}

func sendFrames(ctx context.Context, endpoint string, tag byte, frames []any, delay time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := websocket.NewConfig(endpoint, "http://127.0.0.1/")
	if err != nil {
		return err
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return err
	}
	defer ws.Close()
	deadline, _ := ctx.Deadline()
	ws.SetDeadline(deadline)
	for i, frame := range frames {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		msg, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		if err = websocket.Message.Send(ws, append([]byte{tag}, msg...)); err != nil {
			return err
		}
	}
	return nil
}

func (d Device) iosTouch(ctx context.Context, a, b Point, duration time.Duration) error {
	endpoint, err := d.serve(ctx)
	if err != nil {
		return err
	}
	if duration == 0 {
		duration = 50 * time.Millisecond
	}
	count := min(63, max(1, int(duration/(16*time.Millisecond))))
	frames := make([]any, 0, count+1)
	for i := 0; i <= count; i++ {
		phase := "move"
		if i == 0 {
			phase = "begin"
		} else if i == count {
			phase = "end"
		}
		t := float64(i) / float64(count)
		frames = append(frames, map[string]any{"type": phase, "x": a.X + (b.X-a.X)*t, "y": a.Y + (b.Y-a.Y)*t})
	}
	return sendFrames(ctx, endpoint.WSURL, 3, frames, duration/time.Duration(count))
}

func (d Device) iosType(ctx context.Context, text string, ascii bool) error {
	endpoint, err := d.serve(ctx)
	if err != nil {
		return err
	}
	if ascii {
		_, err = run(ctx, 20*time.Second, "", "serve-sim", "type", "-d", d.ID, "--", text)
		return err
	}
	if _, err = run(ctx, 10*time.Second, text, "xcrun", "simctl", "pbcopy", d.ID); err != nil {
		return err
	}
	data, err := run(ctx, 10*time.Second, "", "xcrun", "simctl", "pbpaste", d.ID)
	if err != nil || string(data) != text {
		return errors.New("无法验证模拟器剪贴板内容")
	}
	// HID keyboard usages for Command-V, in press/release order.
	return sendFrames(ctx, endpoint.WSURL, 6, []any{
		map[string]any{"type": "down", "usage": 227}, map[string]any{"type": "down", "usage": 25},
		map[string]any{"type": "up", "usage": 25}, map[string]any{"type": "up", "usage": 227},
	}, 16*time.Millisecond)
}

// RawPoint maps a position on an upright preview back to the helper's
// native touch axes. Android and already upright frames have rotation zero.
func RawPoint(p Point, rotation int) Point {
	switch rotation {
	case 90:
		return Point{p.Y, 1 - p.X}
	case -90:
		return Point{1 - p.Y, p.X}
	case 180:
		return Point{1 - p.X, 1 - p.Y}
	}
	return p
}

func (s iosSession) video(parent context.Context, display func(Frame)) {
	u, err := url.Parse(s.StreamURL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil || !strings.HasSuffix(u.Path, "/stream.mjpeg") {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	q := u.Query()
	q.Set("raw", "1")
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return
	}
	client := http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 5 * time.Second, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return
	}
	var orientation atomic.Int32
	go s.orientation(ctx, &orientation)
	reader := jpegStream(response.Body)
	watchdog := time.AfterFunc(10*time.Second, cancel)
	defer watchdog.Stop()
	for ctx.Err() == nil {
		img, err := reader.next()
		if err != nil {
			return
		}
		watchdog.Reset(30 * time.Second)
		degrees := int(orientation.Load())
		if img.Bounds().Dx() > img.Bounds().Dy() && degrees != 180 {
			degrees = 0
		}
		display(Frame{Image: img, Source: "serve-sim", Rotation: degrees})
	}
}

func (s iosSession) orientation(ctx context.Context, angle *atomic.Int32) {
	cfg, err := websocket.NewConfig(s.WSURL, "http://127.0.0.1/")
	if err != nil {
		return
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	ws.MaxPayloadBytes = 64 << 10
	for {
		var msg []byte
		if websocket.Message.Receive(ws, &msg) != nil {
			return
		}
		var config struct{ Orientation string }
		if len(msg) > 1 && msg[0] == 130 && json.Unmarshal(msg[1:], &config) == nil {
			switch config.Orientation {
			case "landscape_left":
				angle.Store(90)
			case "landscape_right":
				angle.Store(-90)
			case "portrait_upside_down":
				angle.Store(180)
			case "portrait":
				angle.Store(0)
			}
		}
	}
}
