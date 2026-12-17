package emulator

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"time"
)

// Screenshot returns a full resolution PNG from the selected device.
func (d Device) Screenshot(ctx context.Context) ([]byte, error) {
	d, err := d.pin(ctx)
	if err != nil {
		return nil, err
	}
	b, err := d.capture(ctx, false)
	if err != nil {
		return nil, err
	}
	if _, err = png.DecodeConfig(bytes.NewReader(b)); err != nil {
		return nil, err
	}
	return b, nil
}

func (d Device) capture(ctx context.Context, fast bool) ([]byte, error) {
	if d.ID == "" || !d.Ready() {
		return nil, errors.New("设备尚未就绪")
	}
	if d.Platform == Android {
		return d.adb(ctx, "exec-out", "screencap", "-p")
	}
	format := "png"
	if fast {
		format = "jpeg"
	}
	return run(ctx, 10*time.Second, "", "xcrun", "simctl", "io", d.ID, "screenshot", "--type="+format, "-")
}

type Frame struct {
	image.Image
	Source   string
	Rotation int // degrees clockwise from raw image to the displayed screen
}

// Stream calls display serially until ctx is cancelled. Screenrecord is
// time-limited. Restart it at EOF and use screenshots if decoding fails.
func (d Device) Stream(ctx context.Context, display func(Frame)) error {
	d, err := d.pin(ctx)
	if err != nil {
		return err
	}
	if d.Platform == IOS && tool("serve-sim") != "" {
		if session, err := d.serve(ctx); err == nil {
			session.video(ctx, display)
		}
	}
	if ffmpeg := tool("ffmpeg"); d.Platform == Android && ffmpeg != "" {
		if tool("scrcpy") != "" {
			_ = d.withScrcpy(ctx, true, func(conn net.Conn) error {
				conn.SetDeadline(time.Time{})
				decodeH264(ctx, ffmpeg, conn, "scrcpy", display)
				return nil
			})
		}
		for ctx.Err() == nil && d.record(ctx, ffmpeg, display) {
		}
	}
	for ctx.Err() == nil {
		b, err := d.capture(ctx, true)
		if err != nil {
			return err
		}
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
			return errors.New("无法解析设备画面")
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			return err
		}
		source := "screencap"
		if kind == "jpeg" {
			source = "simctl"
		}
		display(Frame{Image: img, Source: source})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	return ctx.Err()
}

func (d Device) record(parent context.Context, ffmpeg string, display func(Frame)) bool {
	ctx, cancel := context.WithTimeout(parent, 185*time.Second)
	defer cancel()
	capture := command(ctx, tool("adb"), d.target("exec-out", "screenrecord", "--output-format=h264", "--bit-rate", "6000000", "-")...)
	pipe, err := capture.StdoutPipe()
	if err != nil {
		return false
	}
	defer pipe.Close()
	if err = capture.Start(); err != nil {
		return false
	}
	defer func() { cancel(); _ = capture.Wait() }()
	start := time.Now()
	decodeH264(ctx, ffmpeg, pipe, "screenrecord", display)
	return time.Since(start) > 170*time.Second
}

func decodeH264(parent context.Context, ffmpeg string, pipe io.ReadCloser, source string, display func(Frame)) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	decode := command(ctx, ffmpeg, "-nostdin", "-loglevel", "error", "-probesize", "32768", "-analyzeduration", "0", "-f", "h264", "-i", "pipe:0", "-vf", "fps=12", "-f", "image2pipe", "-vcodec", "mjpeg", "-q:v", "4", "pipe:1")
	decode.Stdin = pipe
	pictures, err := decode.StdoutPipe()
	if err != nil {
		return
	}
	defer pictures.Close()
	if err = decode.Start(); err != nil {
		return
	}
	defer func() { cancel(); _ = decode.Wait() }()
	reader := jpegStream(pictures)
	watchdog := time.AfterFunc(8*time.Second, cancel)
	defer watchdog.Stop()

	for {
		img, err := reader.next()
		if err != nil {
			return
		}
		watchdog.Reset(20 * time.Second)
		display(Frame{Image: img, Source: source})
	}
}

// jpeg.Decode may read beyond EOI. Frame the byte stream before decoding
// so adjacent frames in a single pipe read cannot eat each other.
type jpegFrames struct{ *bufio.Scanner }

func jpegStream(r io.Reader) jpegFrames {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	offset := 0
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.Index(data[offset:], []byte{0xff, 0xd9}); i >= 0 {
			end := offset + i + 2
			offset = 0
			if start := bytes.Index(data[:end], []byte{0xff, 0xd8}); start >= 0 {
				return end, data[start:end], nil
			}
			return end, nil, nil
		}
		offset = max(0, len(data)-1)
		return 0, nil, nil
	})
	return jpegFrames{scanner}
}

func (f jpegFrames) next() (image.Image, error) {
	if !f.Scan() {
		if err := f.Err(); err != nil {
			return nil, err
		}
		return nil, io.EOF
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(f.Bytes()))
	if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return nil, errors.New("无效的视频画面")
	}
	return jpeg.Decode(bytes.NewReader(f.Bytes()))
}
