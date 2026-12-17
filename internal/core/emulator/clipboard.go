package emulator

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Clipboard transfers are explicit. Never poll, mirror, or log either clipboard.
func (d Device) ReadClipboard(ctx context.Context) (string, error) {
	return d.clipboard(ctx, nil, false)
}
func (d Device) WriteClipboard(ctx context.Context, text string) error {
	_, err := d.clipboard(ctx, &text, false)
	return err
}

var versionLine = regexp.MustCompile(`^scrcpy ([2-9][.][0-9]+(?:[.][0-9]+)?)\b`)

func scrcpyServer(ctx context.Context) (string, string, error) {
	b, err := run(ctx, 5*time.Second, "", "scrcpy", "--version")
	match := versionLine.FindSubmatch(b)
	if err != nil || match == nil {
		return "", "", errors.New("Android 剪贴板和中文输入需要本机安装 scrcpy 2.4 或更高版本")
	}
	bin, _ := filepath.EvalSymlinks(tool("scrcpy"))
	dir := filepath.Dir(bin)
	for _, path := range []string{os.Getenv("SCRCPY_SERVER_PATH"), filepath.Join(dir, "scrcpy-server"), filepath.Join(dir, "scrcpy-server.jar"), filepath.Join(dir, "..", "share", "scrcpy", "scrcpy-server"), "/usr/share/scrcpy/scrcpy-server"} {
		if st, err := os.Stat(path); filepath.IsAbs(path) && err == nil && st.Mode().IsRegular() {
			return path, string(match[1]), nil
		}
	}
	return "", "", errors.New("请将 SCRCPY_SERVER_PATH 设为与 scrcpy 配套的服务端文件")
}

func (d Device) clipboard(ctx context.Context, text *string, paste bool) (string, error) {
	if d.Platform != Android || !d.Ready() || d.ID == "" {
		return "", errors.New("请先连接 Android 设备")
	}
	if text != nil && (len(*text) > 1<<16 || !utf8.ValidString(*text)) {
		return "", errors.New("剪贴板文字需为 UTF-8 且不超过 64 KB")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	d, err := d.pin(ctx)
	if err != nil {
		return "", err
	}
	var result string
	err = d.withScrcpy(ctx, false, func(conn net.Conn) error {
		var err error
		result, err = transferClipboard(conn, text, paste)
		return err
	})
	return result, err
}

// withScrcpy expects a pinned device.
func (d Device) withScrcpy(parent context.Context, video bool, use func(net.Conn) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	jar, version, err := scrcpyServer(ctx)
	if err != nil {
		return err
	}
	// Isolate both the socket and our temporary payload from other sessions.
	var nonce [4]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	nonce[0] &= 127
	id := fmt.Sprintf("%x", nonce)
	remote := "/data/local/tmp/alcove-" + id + ".jar"
	if _, err = d.adb(ctx, "push", jar, remote); err != nil {
		return err
	}
	cleanup := func(args ...string) {
		clean, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_, _ = d.adb(clean, args...)
	}
	defer cleanup("shell", "rm", "-f", remote)
	out, err := d.adb(ctx, "forward", "tcp:0", "localabstract:scrcpy_"+id)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 16)
	if err != nil || port == 0 {
		return errors.New("adb 没有返回有效的本地端口")
	}
	number := strconv.Itoa(int(port))
	defer cleanup("forward", "--remove", "tcp:"+number)
	args := d.target("shell", "CLASSPATH="+remote, "app_process", "/", "com.genymobile.scrcpy.Server", version,
		"scid="+id, "tunnel_forward=true", "audio=false", "clipboard_autosync=false", "send_device_meta=false", "cleanup=false")
	if video {
		args = append(args, "control=false", "video_codec=h264", "send_frame_meta=false", "send_codec_meta=false", "max_fps=15")
	} else {
		args = append(args, "video=false", "control=true")
	}
	c := command(ctx, tool("adb"), args...)
	if err = c.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait(); close(exited) }()
	defer func() { cancel(); <-exited }()
	startup := time.NewTimer(8 * time.Second)
	defer startup.Stop()
	// adb forward accepts before app_process has started listening. Only the
	// server's dummy byte proves that this connection reached the socket.
	for {
		select {
		case <-startup.C:
			return errors.New("设备上的 scrcpy 启动超时")
		case <-exited:
			return errors.New("设备上的 scrcpy 启动失败，请检查版本和设备授权")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+number)
		if err != nil {
			continue
		}
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		var hello [1]byte
		if _, err = io.ReadFull(conn, hello[:]); err != nil || hello[0] != 0 {
			conn.Close()
			continue
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		return use(conn)
	}
}

// scrcpy control protocol: GET_CLIPBOARD (no copy key), or SET_CLIPBOARD
// with sequence 1. Wait for the device response before dropping the socket.
func transferClipboard(rw io.ReadWriter, text *string, paste bool) (string, error) {
	request := []byte{8, 0}
	if text != nil {
		request = make([]byte, 14+len(*text))
		request[0], request[8] = 9, 1
		if paste {
			request[9] = 1
		}
		binary.BigEndian.PutUint32(request[10:], uint32(len(*text)))
		copy(request[14:], *text)
	}
	if _, err := rw.Write(request); err != nil {
		return "", err
	}
	var response [9]byte
	if text != nil {
		if _, err := io.ReadFull(rw, response[:]); err != nil {
			return "", err
		}
		if response[0] != 1 || binary.BigEndian.Uint64(response[1:]) != 1 {
			return "", errors.New("设备没有确认写入剪贴板")
		}
		return "", nil
	}
	if _, err := io.ReadFull(rw, response[:5]); err != nil {
		return "", err
	}
	n := binary.BigEndian.Uint32(response[1:])
	if response[0] != 0 || n > 1<<18 {
		return "", errors.New("无效的剪贴板响应")
	}
	data := make([]byte, n)
	_, err := io.ReadFull(rw, data)
	return string(data), err
}
