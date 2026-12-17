package emulator

import (
	"encoding/json"
	"image"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }

// An emulator's serial is its port. After another AVD took the port, nothing
// may reach it in the name of the one the user picked.
func TestEmulatorReusedSerial(t *testing.T) {
	dir := fakeTools(t, map[string]string{"emulator": "exit 0", "scrcpy": "echo called >> $FIXTURE/args", "adb": `
case "$*" in
"devices -l") /bin/cat "$FIXTURE/devices"; exit;;
"-s emulator-5554 emu avd name") /bin/cat "$FIXTURE/avd"; exit;;
*getprop*) /bin/cat "$FIXTURE/serialno"; exit;;
esac
echo "$*" >> "$FIXTURE/args"
echo Success`})
	apk := filepath.Join(dir, "a.apk")
	write(t, apk, "")
	pick := func(devices, avd, serialno string) Device {
		t.Helper()
		write(t, filepath.Join(dir, "devices"), devices)
		write(t, filepath.Join(dir, "avd"), avd)
		write(t, filepath.Join(dir, "serialno"), serialno)
		list, err := List(t.Context(), Android)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0]
	}
	refuses := func(name string, d Device) {
		t.Helper()
		os.Remove(filepath.Join(dir, "args"))
		ctx := t.Context()
		_, shotErr := d.Screenshot(ctx)
		_, logErr := d.Logs(ctx, 5)
		_, readErr := d.ReadClipboard(ctx)
		for what, err := range map[string]error{
			"install": d.Install(ctx, apk), "type": d.Type(ctx, "secret"), "paste": d.Type(ctx, "密码"),
			"clipboard": d.WriteClipboard(ctx, "secret"), "read": readErr, "tap": d.Tap(ctx, Point{}, image.Pt(1, 2)),
			"rotate": d.Rotate(ctx, true), "home": d.Button(ctx, "home"), "stream": d.Stream(ctx, func(Frame) {}),
			"screenshot": shotErr, "logs": logErr,
		} {
			if err != errDeviceChanged {
				t.Errorf("%s: %s: %v", name, what, err)
			}
		}
		if got := read(filepath.Join(dir, "args")); got != "" {
			t.Errorf("%s: sent %s", name, got)
		}
	}

	a := pick("emulator-5554 device transport_id:3\n", "A\r\nOK\r\n", "")
	if err := a.Install(t.Context(), apk); err != nil {
		t.Fatal(err)
	}
	if got := read(filepath.Join(dir, "args")); got != "-t 3 install "+apk+"\n" {
		t.Fatalf("not bound to the connection: %q", got)
	}
	// The same AVD on a new connection is still the one picked.
	pick("emulator-5554 device transport_id:4\n", "A\r\nOK\r\n", "")
	os.Remove(filepath.Join(dir, "args"))
	if err := a.Install(t.Context(), apk); err != nil || !strings.HasPrefix(read(filepath.Join(dir, "args")), "-t 4 ") {
		t.Fatal(err, read(filepath.Join(dir, "args")))
	}
	pick("emulator-5554 device transport_id:5\n", "B\r\nOK\r\n", "")
	refuses("other AVD", a)
	// Also when a restarted adb server counts transports from the start.
	pick("emulator-5554 device transport_id:3\n", "B\r\nOK\r\n", "")
	refuses("same transport number", a)
	write(t, filepath.Join(dir, "devices"), "emulator-5554 offline transport_id:3\n")
	refuses("offline", a)

	nameless := pick("emulator-5554 device transport_id:6\n", "KO: unknown\n", "")
	if err := nameless.Button(t.Context(), "home"); err != nil {
		t.Fatal(err)
	}
	pick("emulator-5554 device transport_id:7\n", "KO: unknown\n", "")
	refuses("nameless", nameless)

	wifi := pick("192.0.2.7:5555 device transport_id:8\n", "", "PHONE1\n")
	pick("192.0.2.7:5555 device transport_id:9\n", "", "PHONE2\n")
	refuses("reused address", wifi)
}

// Scaled video must not scale where a touch lands.
func TestEmulatorTouchOnScaledVideo(t *testing.T) {
	dir := fakeTools(t, map[string]string{"adb": `
case "$*" in
"devices -l") echo "serial device transport_id:1";;
*"dumpsys window displays") /bin/cat "$FIXTURE/displays";;
*"wm size") echo "Physical size: 1440x2560"; echo "Override size: 1080x1920";;
*) echo "$*" >> "$FIXTURE/args";;
esac`})
	d := Device{Platform: Android, ID: "serial", State: "device"}
	for _, tc := range []struct {
		displays string
		at       Point
		frame    image.Point
		want     string
	}{
		{"mDisplayId=0\n cur=1080x1920", Point{.5, .5}, image.Pt(720, 1280), "540 960"},
		{"mDisplayId=0\n cur=1080x1920", Point{.25, .75}, image.Pt(360, 640), "270 1440"},
		{"mDisplayId=2\n cur=10x10\nmDisplayId=0\n cur=1080x1920", Point{.5, .5}, image.Point{}, "540 960"},
		// screenrecord's 720x1280 fallback of a 1080x2400 screen: 576 wide, centered.
		{"mDisplayId=0\n cur=1080x2400", Point{.5, .5}, image.Pt(720, 1280), "540 1200"},
		{"mDisplayId=0\n cur=1080x2400", Point{72. / 720, 0}, image.Pt(720, 1280), "0 0"},
		{"mDisplayId=0\n cur=1080x2400", Point{216. / 720, 1}, image.Pt(720, 1280), "270 2399"},
		{"mDisplayId=0\n cur=1080x2400", Point{.02, .5}, image.Pt(720, 1280), ""},
		// The device turned while an upright video was running.
		{"mDisplayId=0\n cur=1920x1080", Point{.5, .5}, image.Pt(720, 1280), "960 540"},
		// No dumpsys: the active size, turned as the picture is.
		{"", Point{.25, .5}, image.Pt(1280, 720), "480 540"},
		{"", Point{.25, .5}, image.Pt(720, 1280), "270 960"},
	} {
		write(t, filepath.Join(dir, "displays"), tc.displays)
		os.Remove(filepath.Join(dir, "args"))
		err := d.Tap(t.Context(), tc.at, tc.frame)
		got := read(filepath.Join(dir, "args"))
		if tc.want == "" && (err == nil || got != "") || tc.want != "" && (err != nil || got != "-t 1 shell input tap "+tc.want+"\n") {
			t.Errorf("%+v: %q %v", tc, got, err)
		}
	}
	write(t, filepath.Join(dir, "displays"), "mDisplayId=0\n cur=1080x2400")
	os.Remove(filepath.Join(dir, "args"))
	if err := d.Swipe(t.Context(), Point{.5, .5}, Point{0, 1}, image.Pt(720, 1280), 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := read(filepath.Join(dir, "args")); got != "-t 1 shell input swipe 540 1200 0 2399 100\n" {
		t.Fatal(got)
	}
}

// A stand-in for the detached server. ps lists it while it lives.
func fakeHelper(t *testing.T, dir string) (pid int, exited chan struct{}) {
	t.Helper()
	c := exec.Command("/bin/sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	exited = make(chan struct{})
	go func() { c.Wait(); close(exited) }()
	t.Cleanup(func() { c.Process.Kill(); <-exited })
	write(t, filepath.Join(dir, "pid"), strconv.Itoa(c.Process.Pid))
	return c.Process.Pid, exited
}

func alive(exited chan struct{}, wait time.Duration) bool {
	select {
	case <-exited:
		return false
	case <-time.After(wait):
		return true
	}
}

func helperTools(t *testing.T) string {
	return fakeTools(t, map[string]string{
		"serve-sim": `: > "$FIXTURE/running"; echo '{"device":"SIM","wsUrl":"ws://127.0.0.1:9/ws"}'`,
		"ps": `echo "    1 /sbin/launchd"
[ -f "$FIXTURE/running" ] || exit 0
read pid < "$FIXTURE/pid"
kill -0 $pid 2>/dev/null || exit 0
echo "$pid node /x/serve-sim.js SIM --port 3100 --host 127.0.0.1 --exit-on-simulator-shutdown"
echo "99999999 node /x/serve-sim.js OTHER --port 3101 --exit-on-simulator-shutdown"`,
	})
}

func TestEmulatorHelperStops(t *testing.T) {
	d := Device{Platform: IOS, ID: "SIM", State: "Booted"}
	t.Run("last release", func(t *testing.T) {
		dir := helperTools(t)
		_, exited := fakeHelper(t, dir)
		first, second := Hold(d), Hold(d)
		if _, err := d.serve(t.Context()); err != nil {
			t.Fatal(err)
		}
		first()
		first() // twice counts once
		if !alive(exited, 400*time.Millisecond) {
			t.Fatal("stopped while another pane shows it")
		}
		second()
		if alive(exited, 10*time.Second) {
			t.Fatal("still running after the last pane closed")
		}
	})
	t.Run("quit", func(t *testing.T) {
		dir := helperTools(t)
		_, exited := fakeHelper(t, dir)
		release := Hold(d)
		defer release()
		if _, err := d.serve(t.Context()); err != nil {
			t.Fatal(err)
		}
		Shutdown(10 * time.Second)
		if alive(exited, time.Second) {
			t.Fatal("still running after Alcove quit")
		}
	})
	t.Run("the user's own", func(t *testing.T) {
		dir := helperTools(t)
		_, exited := fakeHelper(t, dir)
		write(t, filepath.Join(dir, "running"), "")
		release := Hold(d)
		if _, err := d.serve(t.Context()); err != nil {
			t.Fatal(err)
		}
		release()
		Shutdown(10 * time.Second)
		if !alive(exited, 300*time.Millisecond) {
			t.Fatal("stopped a server Alcove did not start")
		}
	})
}

func TestEmulatorIOSText(t *testing.T) {
	frames := make(chan string, 64)
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		for {
			var msg []byte
			if websocket.Message.Receive(ws, &msg) != nil {
				frames <- "end"
				return
			}
			var key struct {
				Type  string
				Usage int
			}
			if len(msg) < 2 || msg[0] != 6 || json.Unmarshal(msg[1:], &key) != nil {
				t.Errorf("bad key %q", msg)
			}
			frames <- key.Type + strconv.Itoa(key.Usage)
		}
	}))
	defer server.Close()
	dir := fakeTools(t, map[string]string{
		"serve-sim": `echo "$*" >> "$FIXTURE/args"
case "$1" in
--detach) printf '{"device":"sim","wsUrl":"%s"}' "$ENDPOINT";;
type) /bin/cat > "$FIXTURE/typed";;
esac`,
		"xcrun": `echo "$*" >> "$FIXTURE/args"
case "$*" in
*AppleKeyboards) [ -f "$FIXTURE/keyboards" ] && exec /bin/cat "$FIXTURE/keyboards"; echo "$MISSING" >&2; exit 1;;
*notifyutil*) echo "$HUB";;
devicectl*) exit 1;;
"simctl pbcopy sim") /bin/cat > "$FIXTURE/pasteboard";;
"simctl pbpaste sim") /bin/cat "$FIXTURE/pasteboard";;
esac`,
	})
	t.Setenv("ENDPOINT", "ws"+strings.TrimPrefix(server.URL, "http"))
	t.Setenv("MISSING", "The domain/default pair of (kCFPreferencesAnyApplication, AppleKeyboards) does not exist")
	d := Device{Platform: IOS, ID: "sim", State: "Booted"}
	const pasteV, pasteDot, enter = "down227 down25 up25 up227 ", "down227 down55 up55 up227 ", "down40 up40 "
	us := `"en_US@sw=QWERTY;hw=Automatic", "emoji@sw=Emoji"`
	for _, tc := range []struct{ keyboards, text, typed, pasted, keys string }{
		{"", "pass word", "pass word", "", ""},
		{us, "--help\n", "--help\n", "", ""},
		{`"fr_FR@sw=AZERTY-French;hw=French"`, "aqzw", "", "aqzw", pasteV},
		{`"en_US@sw=QWERTY;hw=Automatic", "fr_FR@sw=AZERTY-French;hw=Automatic"`, "a", "", "a", pasteV},
		{`"en_US@sw=QWERTY;hw=Dvorak"`, "secret\n", "", "secret", pasteDot + enter},
		{us, "密码\r\n", "", "密码", pasteV + enter},
		{us, strings.Repeat("a", maxTypedKeys+1), "", strings.Repeat("a", maxTypedKeys+1), pasteV},
		{"broken", "abc", "", "abc", pasteV},
	} {
		for _, name := range []string{"typed", "pasteboard", "args", "keyboards"} {
			os.Remove(filepath.Join(dir, name))
		}
		if tc.keyboards != "" {
			write(t, filepath.Join(dir, "keyboards"), "(\n"+tc.keyboards+"\n)\n")
		}
		if err := d.Type(t.Context(), tc.text); err != nil {
			t.Errorf("%q: %v", tc.text, err)
			continue
		}
		keys := ""
		if tc.keys != "" {
			for f := range frames {
				if f == "end" {
					break
				}
				keys += f + " "
			}
		}
		if typed, pasted := read(filepath.Join(dir, "typed")), read(filepath.Join(dir, "pasteboard")); typed != tc.typed || pasted != tc.pasted || keys != tc.keys {
			t.Errorf("%s %.20q: typed %q pasted %.20q keys %q", tc.keyboards, tc.text, typed, pasted, keys)
		}
		if len(tc.text) > 3 && strings.Contains(read(filepath.Join(dir, "args")), strings.TrimSpace(tc.text)) {
			t.Errorf("text in the arguments: %s", read(filepath.Join(dir, "args")))
		}
	}
	t.Setenv("HUB", deviceHubKey+" 1")
	if d.Type(t.Context(), "a") == nil || d.Tap(t.Context(), Point{}, image.Point{}) == nil {
		t.Error("input that Device Hub swallows reported success")
	}
}
