package emulator

import (
	"context"
	"errors"
	"image"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errDeviceChanged = errors.New("设备已断开，或这个连接已换成另一台设备。请点「切换设备」重新选择")

// networked reports a serial that is only an address, which another device
// can take over. USB serials and simulator UDIDs belong to one device.
func networked(serial string) bool { return strings.Contains(serial, ":") }

func androidRows(raw []byte) []Device {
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
			if id, ok := strings.CutPrefix(field, "transport_id:"); ok {
				if _, err := strconv.ParseUint(id, 10, 64); err == nil {
					d.transport = id
				}
			}
		}
		devices = append(devices, d)
	}
	return devices
}

// identify fills in who is behind a reusable serial: an emulator's is made
// from its console port, a network device's is its address.
func (d *Device) identify(ctx context.Context) {
	if !d.Ready() {
		return
	}
	if strings.HasPrefix(d.ID, "emulator-") {
		// adb emu understands only -s: it talks to the console port.
		b, err := run(ctx, 15*time.Second, "", "adb", "-s", d.ID, "emu", "avd", "name")
		if err != nil {
			return
		}
		name, _, _ := strings.Cut(string(b), "\n")
		if name = strings.TrimSpace(name); name != "" && name != "OK" && !strings.HasPrefix(name, "KO") {
			d.AVD = name
		}
	} else if networked(d.ID) {
		if b, err := d.adb(ctx, "shell", "getprop", "ro.serialno"); err == nil {
			d.hardware = strings.TrimSpace(string(b))
		}
	}
}

// pin checks that d is still the device the user picked and returns it
// addressed by its current adb transport. Unlike a serial, a transport is
// never handed to the next device, so later commands cannot reach another
// one even if the connection changes halfway.
func (d Device) pin(ctx context.Context) (Device, error) {
	if !d.Ready() || d.ID == "" {
		return Device{}, errors.New("请先连接设备")
	}
	if d.Platform != Android {
		return d, nil
	}
	raw, err := run(ctx, 12*time.Second, "", "adb", "devices", "-l")
	if err != nil {
		return Device{}, err
	}
	var found []Device
	for _, row := range androidRows(raw) {
		if row.ID != d.ID || !row.Ready() {
			continue
		}
		found = append(found, row)
		if row.transport != "" && row.transport == d.transport {
			found = []Device{row}
			break
		}
	}
	if len(found) != 1 {
		return Device{}, errDeviceChanged
	}
	live := found[0]
	live.identify(ctx)
	if ctx.Err() != nil {
		return Device{}, ctx.Err()
	}
	reusable := strings.HasPrefix(d.ID, "emulator-") || networked(d.ID)
	unnamed := reusable && d.AVD == "" && d.hardware == ""
	if live.AVD != d.AVD || live.hardware != d.hardware || unnamed && (d.transport == "" || live.transport != d.transport) {
		return Device{}, errDeviceChanged
	}
	live.Name = d.Name
	return live, nil
}

// target selects the device in an adb command line.
func (d Device) target(args ...string) []string {
	if d.transport != "" {
		return append([]string{"-t", d.transport}, args...)
	}
	return append([]string{"-s", d.ID}, args...)
}

var (
	currentSize  = regexp.MustCompile(`\bcur=(\d+)x(\d+)`)
	overrideSize = regexp.MustCompile(`Override size:\s*(\d+)x(\d+)`)
	physicalSize = regexp.MustCompile(`Physical size:\s*(\d+)x(\d+)`)
)

func parseSize(re *regexp.Regexp, b []byte) (image.Point, bool) {
	m := re.FindSubmatch(b)
	if m == nil {
		return image.Point{}, false
	}
	w, _ := strconv.Atoi(string(m[1]))
	h, _ := strconv.Atoi(string(m[2]))
	return image.Pt(w, h), w > 0 && h > 0
}

// inputSize is the coordinate space of "adb shell input" as the screen is
// turned now. Video can be smaller, so its size says nothing about this.
func (d Device) inputSize(ctx context.Context, frame image.Point) (image.Point, error) {
	if b, err := d.adb(ctx, "shell", "dumpsys", "window", "displays"); err == nil {
		// Other displays may be listed before the built-in one.
		if i := strings.Index(string(b), "mDisplayId=0"); i >= 0 {
			b = b[i:]
		}
		if size, ok := parseSize(currentSize, b); ok {
			return size, nil
		}
	}
	b, err := d.adb(ctx, "shell", "wm", "size")
	if err != nil {
		return image.Point{}, err
	}
	size, ok := parseSize(overrideSize, b)
	if !ok {
		size, ok = parseSize(physicalSize, b)
	}
	if !ok {
		return image.Point{}, errors.New("读不到设备屏幕尺寸，无法操作画面")
	}
	// wm size ignores rotation. The picture shows which way it is turned.
	if frame.X != frame.Y && (frame.X > frame.Y) != (size.X > size.Y) {
		size.X, size.Y = size.Y, size.X
	}
	return size, nil
}

// devicePixel maps a position on a video frame to device pixels. A frame of
// another shape shows the screen centered between black bars.
func devicePixel(p Point, frame, device image.Point) (x, y int, inside bool) {
	u, v := p.X, p.Y
	if frame.X > 0 && frame.Y > 0 {
		fw, fh, dw, dh := float64(frame.X), float64(frame.Y), float64(device.X), float64(device.Y)
		scale := min(fw/dw, fh/dh)
		w, h := dw*scale, dh*scale
		u, v = (p.X*fw-(fw-w)/2)/w, (p.Y*fh-(fh-h)/2)/h
	}
	// Encoders round sizes to whole blocks, so allow for a sliver.
	const slack = .01
	inside = u >= -slack && u <= 1+slack && v >= -slack && v <= 1+slack
	pixel := func(v float64, n int) int { return max(0, min(n-1, int(math.Round(v*float64(n))))) }
	return pixel(u, device.X), pixel(v, device.Y), inside
}
