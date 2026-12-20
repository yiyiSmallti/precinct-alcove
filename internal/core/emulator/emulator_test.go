package emulator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestEmulatorSimulatorInventory(t *testing.T) {
	devices, err := simulators([]byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[
 {"name":"Phone","udid":"1","state":"Shutdown"},{"name":"Phone","udid":"2","state":"Booted"},{"udid":"3","isAvailable":false},{"availabilityError":"missing","udid":"4"}],
 "com.apple.CoreSimulator.SimRuntime.watchOS-11-1":[{"udid":"5"}]}}`))
	if err != nil || len(devices) != 2 || devices[0].ID != "2" || !devices[0].Ready() || !devices[1].CanBoot() || devices[1].Runtime != "27.2" {
		t.Fatalf("%+v %v", devices, err)
	}
}

func fakeTools(t *testing.T, tools map[string]string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test fixtures")
	}
	dir := t.TempDir()
	for name, script := range tools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("FIXTURE", dir)
	return dir
}

func TestEmulatorADB(t *testing.T) {
	dir := fakeTools(t, map[string]string{
		"emulator": "echo Pixel; echo Cold",
		"adb": `echo "$*" >> "$FIXTURE/args"
case "$*" in
"devices -l") printf 'List of devices attached\nemulator-5554 device model:Pixel_X\nusb unauthorized\n';;
"-s emulator-5554 emu avd name") printf 'Pixel\r\nOK\r\n';;
"-s emulator-5554 shell dumpsys window displays") echo "  Display: mDisplayId=0"; echo "    init=1080x1920 420dpi cur=1080x1920 app=1080x1794";;
"-s emulator-5554 shell sh") /bin/cat >> "$FIXTURE/script";;
"-s emulator-5554 logcat "*) printf 'one\ntwo\nthree\n';;
"-s emulator-5554 install "*) echo Success;;
"-s emulator-5554 exec-out screencap -p") /bin/cat "$FIXTURE/s.png";;
esac`,
		"scrcpy": "exit 1", "ffmpeg": "exit 1",
	})
	ctx := t.Context()
	devices, err := List(ctx, Android)
	if err != nil || len(devices) != 3 || devices[0].AVD != "Pixel" || devices[1].Ready() || devices[2].AVD != "Cold" || !devices[2].CanBoot() {
		t.Fatalf("%+v %v", devices, err)
	}
	d := devices[0]
	size := image.Pt(1080, 1920)
	if d.Tap(ctx, Point{math.NaN(), 0}, size) == nil || d.Tap(ctx, Point{0, 1.1}, size) == nil || devices[1].Tap(ctx, Point{}, size) == nil {
		t.Fatal("accepted invalid touch")
	}
	if err = d.Tap(ctx, Point{1, 0.5}, size); err != nil {
		t.Fatal(err)
	}
	if err = d.Swipe(ctx, Point{.5, .5}, Point{0, 1}, size, 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err = d.Type(ctx, "a ' ;$()%s"); err != nil {
		t.Fatal(err)
	}
	if err = d.Rotate(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = d.AutoRotate(ctx); err != nil {
		t.Fatal(err)
	}
	if lines, err := d.Logs(ctx, 2); err != nil || lines != "two\nthree" {
		t.Fatal(lines, err)
	}
	apk := filepath.Join(dir, "an app.apk")
	if err = os.WriteFile(apk, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = d.Install(ctx, apk); err != nil {
		t.Fatal(err)
	}
	if d.Install(ctx, "relative.apk") == nil {
		t.Fatal("accepted relative path")
	}
	trace, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"shell input tap 1079 960", "shell input swipe 540 960 0 1919 300", "shell wm user-rotation lock 1", "shell wm user-rotation free", "install " + apk} {
		if !strings.Contains(string(trace), "-s emulator-5554 "+want+"\n") {
			t.Errorf("missing %q in %s", want, trace)
		}
	}
	// Typed text can be a password, and adb's arguments are public here.
	if strings.Contains(string(trace), "input text") {
		t.Errorf("text in the arguments: %s", trace)
	}
	script, _ := os.ReadFile(filepath.Join(dir, "script"))
	if want := `input text 'a%s'\''%s;$()%' </dev/null || exit 1` + "\ninput text 's' </dev/null || exit 1\nexit 0\n"; string(script) != want {
		t.Errorf("typed %q, want %q", script, want)
	}
	var data bytes.Buffer
	if err = png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 4))); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "s.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := d.Screenshot(ctx)
	if err != nil || !bytes.Equal(b, data.Bytes()) {
		t.Fatal("wrong screenshot", err)
	}
	stream, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := 0
	err = d.Stream(stream, func(f Frame) {
		if f.Source != "screencap" || f.Bounds().Size() != image.Pt(3, 4) {
			t.Errorf("wrong frame %+v", f)
		}
		frames++
		cancel()
	})
	if !errors.Is(err, context.Canceled) || frames != 1 {
		t.Fatal(frames, err)
	}
}

func TestEmulatorIOSTouch(t *testing.T) {
	messages := make(chan []byte, 64)
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer close(messages)
		for {
			var msg []byte
			if websocket.Message.Receive(ws, &msg) != nil {
				return
			}
			messages <- msg
		}
	}))
	defer server.Close()
	fakeTools(t, map[string]string{"serve-sim": `printf '{"device":"sim","wsUrl":"%s"}' "$ENDPOINT"`, "xcrun": `[ "$*" = "simctl bootstatus sim -b" ]`})
	t.Setenv("ENDPOINT", "ws"+strings.TrimPrefix(server.URL, "http"))
	d, err := (Device{Platform: IOS, ID: "sim", State: "Shutdown"}).Boot(t.Context())
	if err != nil || !d.Ready() {
		t.Fatal(d, err)
	}
	err = d.Swipe(t.Context(), Point{.2, 0}, Point{.2, 1}, image.Point{}, 32*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	for i, phase := range []string{"begin", "move", "end"} {
		msg := <-messages
		var touch struct {
			Type string
			X, Y float64
		}
		if len(msg) == 0 || msg[0] != 3 || json.Unmarshal(msg[1:], &touch) != nil || touch.Type != phase || touch.X != .2 || touch.Y != float64(i)/2 {
			t.Fatalf("touch %d: %q", i, msg)
		}
	}
	t.Setenv("ENDPOINT", "ws://192.0.2.1:80")
	if _, err = d.serve(t.Context()); err == nil {
		t.Fatal("accepted nonlocal input socket")
	}
}

type clipboardPipe struct {
	*bytes.Reader
	out bytes.Buffer
}

func (p *clipboardPipe) Write(b []byte) (int, error) { return p.out.Write(b) }

func TestEmulatorClipboard(t *testing.T) {
	p := &clipboardPipe{Reader: bytes.NewReader([]byte{1, 0, 0, 0, 0, 0, 0, 0, 1})}
	value := "中文"
	if _, err := transferClipboard(p, &value, true); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.out.Bytes(), append([]byte{9, 0, 0, 0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 6}, value...)) {
		t.Fatal(p.out.Bytes())
	}
	p.out.Reset()
	p.Reset(append([]byte{0, 0, 0, 0, 6}, value...))
	if got, err := transferClipboard(p, nil, false); err != nil || got != value || !bytes.Equal(p.out.Bytes(), []byte{8, 0}) {
		t.Fatal(got, err)
	}
	p.Reset([]byte{0, 255, 255, 255, 255})
	if _, err := transferClipboard(p, nil, false); err == nil {
		t.Fatal("accepted invalid length")
	}
}

func TestEmulatorMJPEG(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 4, 8)), nil); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stream.mjpeg" || r.URL.Query().Get("raw") != "1" {
			t.Errorf("bad request %s", r.URL)
		}
		w.Write(img.Bytes())
		w.Write(img.Bytes())
	}))
	defer srv.Close()
	session := iosSession{StreamURL: srv.URL + "/stream.mjpeg"}
	count := 0
	session.video(t.Context(), func(frame Frame) {
		count++
		if frame.Source != "serve-sim" || frame.Bounds().Size() != image.Pt(4, 8) {
			t.Error("bad video frame")
		}
	})
	if count != 2 {
		t.Fatalf("decoded %d frames", count)
	}
	p := Point{.25, .5}
	if RawPoint(p, 90) != (Point{.5, .75}) || RawPoint(p, -90) != (Point{.5, .25}) || RawPoint(p, 180) != (Point{.75, .5}) || RawPoint(p, 0) != p {
		t.Fatal("orientation mapping")
	}
}

func TestEmulatorScrcpySession(t *testing.T) {
	dir := fakeTools(t, map[string]string{
		"scrcpy":        "echo 'scrcpy 3.1 <test>'",
		"scrcpy-server": "exit 0",
		"adb": `echo "$*" >> "$FIXTURE/args"
 case "$*" in
 "devices -l") echo "phone device";;
 *"forward tcp:0"*) echo "$PORT";;
 *app_process*) exec /bin/sleep 10;;
 esac`,
	})
	t.Setenv("SCRCPY_SERVER_PATH", filepath.Join(dir, "scrcpy-server"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("PORT", strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	go func() {
		conn, e := listener.Accept()
		if e != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		conn.Write([]byte{0})
		var query [2]byte
		if _, e = io.ReadFull(conn, query[:]); e == nil && query == [2]byte{8, 0} {
			conn.Write([]byte{0, 0, 0, 0, 3, 'a', 'b', 'c'})
		}
	}()
	d := Device{ID: "phone", Platform: Android, State: "device"}
	text, err := d.ReadClipboard(t.Context())
	if err != nil || text != "abc" {
		t.Fatal(text, err)
	}
	trace, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"-s phone push ", "forward tcp:0 localabstract:scrcpy_", "video=false control=true", "forward --remove tcp:", "shell rm -f /data/local/tmp/alcove-"} {
		if !strings.Contains(string(trace), want) {
			t.Fatalf("missing %q in %s", want, trace)
		}
	}
}

func TestEmulatorScreenrecord(t *testing.T) {
	dir := fakeTools(t, map[string]string{
		"adb": `[ "$1" = devices ] && echo "serial device" && exit
[ "$1 $2 $3 $4" = "-s serial exec-out screenrecord" ] && echo video`,
		"scrcpy": "exit 1",
		"ffmpeg": `read value
 [ "$value" = video ] && /bin/cat "$FIXTURE/picture"`,
	})
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 10, 20)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "picture"), img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := Device{Platform: Android, ID: "serial", State: "device"}
	err := d.Stream(ctx, func(f Frame) {
		if f.Source != "screenrecord" {
			t.Errorf("source %q", f.Source)
		}
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stream: %v", err)
	}
}
