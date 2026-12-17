package shell

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

const soundSampleRate = 44100

// synthesizeNotificationWAV generates a 16-bit mono 44.1kHz PCM WAV for one of
// the built-in notification tones, scaled by volume (0..100).
func synthesizeNotificationWAV(sound string, volume int) ([]byte, error) {
	vol := float64(app.ClampNotificationVolume(volume)) / 100.0
	var samples []float64
	switch sound {
	case app.NotificationSoundTwoTone:
		samples = synthTwoTone()
	case app.NotificationSoundBong:
		samples = synthBong()
	case app.NotificationSoundThump:
		samples = synthThump()
	case app.NotificationSoundBlip:
		samples = synthBlip()
	case app.NotificationSoundSonar:
		samples = synthSonar()
	case app.NotificationSoundBlop:
		samples = synthBlop()
	case app.NotificationSoundDing:
		samples = synthDing()
	case app.NotificationSoundClack:
		samples = synthClack()
	case app.NotificationSoundBeep:
		samples = synthBeep()
	default:
		return nil, fmt.Errorf("未知的内置提示音：%s", sound)
	}
	return encodeWAV16Mono(samples, soundSampleRate, vol), nil
}

func envAttackDecay(t, attack, decay float64) float64 {
	if t < 0 {
		return 0
	}
	a := 1.0
	if attack > 0 && t < attack {
		a = t / attack
	}
	return a * math.Exp(-t/decay)
}

func synthTwoTone() []float64 {
	n := int(0.30 * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		var v float64
		if t < 0.14 {
			v += 0.55 * envAttackDecay(t, 0.008, 0.065) * math.Sin(2*math.Pi*587.33*t)
		}
		if t >= 0.11 {
			t2 := t - 0.11
			v += 0.6 * envAttackDecay(t2, 0.008, 0.09) * math.Sin(2*math.Pi*880.0*t2)
		}
		out[i] = v
	}
	return out
}

func synthBong() []float64 {
	n := int(0.40 * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		e1 := envAttackDecay(t, 0.006, 0.14)
		e2 := envAttackDecay(t, 0.006, 0.08)
		out[i] = 0.50*e1*math.Sin(2*math.Pi*261.63*t) +
			0.22*e2*math.Sin(2*math.Pi*523.25*t) +
			0.10*e2*math.Sin(2*math.Pi*784.88*t)
	}
	return out
}

func synthThump() []float64 {
	n := int(0.18 * soundSampleRate)
	out := make([]float64, n)
	phase := 0.0
	for i := range n {
		t := float64(i) / soundSampleRate
		freq := 65.0 + 115.0*math.Exp(-t/0.035)
		phase += 2 * math.Pi * freq / soundSampleRate
		out[i] = 0.72 * envAttackDecay(t, 0.004, 0.055) * math.Sin(phase)
	}
	return out
}

func synthBlip() []float64 {
	n := int(0.13 * soundSampleRate)
	out := make([]float64, n)
	phase := 0.0
	for i := range n {
		t := float64(i) / soundSampleRate
		freq := 660.0 + 360.0*(t/0.13)
		phase += 2 * math.Pi * freq / soundSampleRate
		out[i] = 0.58 * envAttackDecay(t, 0.004, 0.045) * math.Sin(phase)
	}
	return out
}

func synthSonar() []float64 {
	n := int(0.38 * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		e := envAttackDecay(t, 0.005, 0.13)
		out[i] = 0.52*e*math.Sin(2*math.Pi*1318.5*t) +
			0.12*envAttackDecay(t, 0.005, 0.06)*math.Sin(2*math.Pi*2637.0*t)
	}
	return out
}

func synthBlop() []float64 {
	n := int(0.16 * soundSampleRate)
	out := make([]float64, n)
	phase := 0.0
	for i := range n {
		t := float64(i) / soundSampleRate
		freq := 360.0 + 420.0*(1.0-math.Exp(-t/0.045))
		phase += 2 * math.Pi * freq / soundSampleRate
		out[i] = 0.62 * envAttackDecay(t, 0.006, 0.055) * math.Sin(phase)
	}
	return out
}

func synthDing() []float64 {
	n := int(0.34 * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		out[i] = 0.48*envAttackDecay(t, 0.004, 0.12)*math.Sin(2*math.Pi*1046.5*t) +
			0.18*envAttackDecay(t, 0.004, 0.06)*math.Sin(2*math.Pi*2093.0*t)
	}
	return out
}

func synthClack() []float64 {
	n := int(0.09 * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		e := envAttackDecay(t, 0.001, 0.014)
		out[i] = 0.65 * e * (0.6*math.Sin(2*math.Pi*1250*t) + 0.4*math.Sin(2*math.Pi*2480*t))
	}
	return out
}

func synthBeep() []float64 {
	dur := 0.18
	n := int(dur * soundSampleRate)
	out := make([]float64, n)
	for i := range n {
		t := float64(i) / soundSampleRate
		fade := 1.0
		if t < 0.01 {
			fade = t / 0.01
		} else if t > dur-0.025 {
			fade = math.Max(0, (dur-t)/0.025)
		}
		out[i] = 0.55 * fade * math.Sin(2*math.Pi*800.0*t)
	}
	return out
}

func encodeWAV16Mono(samples []float64, sampleRate int, gain float64) []byte {
	dataLen := len(samples) * 2
	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataLen))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(buf[22:24], 1)  // mono
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)  // block align
	binary.LittleEndian.PutUint16(buf[34:36], 16) // bits per sample
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataLen))
	for i, s := range samples {
		v := s * gain
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		binary.LittleEndian.PutUint16(buf[44+i*2:46+i*2], uint16(int16(math.Round(v*32767))))
	}
	return buf
}

// scaleWAVVolume scales 16-bit PCM samples in a standard WAV payload by volume
// (0..100). It returns false if data is not a 16-bit PCM WAV.
func scaleWAVVolume(data []byte, volume int) ([]byte, bool) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, false
	}
	gain := float64(app.ClampNotificationVolume(volume)) / 100.0
	out := append([]byte(nil), data...)
	offset := 12
	var pcm16 bool
	dataOff, dataSize := -1, 0
	for offset+8 <= len(out) {
		id := string(out[offset : offset+4])
		sz := int(binary.LittleEndian.Uint32(out[offset+4 : offset+8]))
		body := offset + 8
		if body+sz > len(out) {
			break
		}
		switch id {
		case "fmt ":
			if sz >= 16 {
				audioFmt := binary.LittleEndian.Uint16(out[body : body+2])
				bits := binary.LittleEndian.Uint16(out[body+14 : body+16])
				pcm16 = audioFmt == 1 && bits == 16
			}
		case "data":
			dataOff, dataSize = body, sz
		}
		offset = body + sz
		if sz%2 == 1 {
			offset++
		}
	}
	if !pcm16 || dataOff < 0 {
		return nil, false
	}
	for i := dataOff; i+1 < dataOff+dataSize; i += 2 {
		sample := int16(binary.LittleEndian.Uint16(out[i : i+2]))
		scaled := int16(math.Round(float64(sample) * gain))
		binary.LittleEndian.PutUint16(out[i:i+2], uint16(scaled))
	}
	return out, true
}

func cachedBuiltInSoundPath(sound string, volume int) (string, error) {
	dir := filepath.Join(os.TempDir(), "alcove-notification-sounds")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	vol := app.ClampNotificationVolume(volume)
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.wav", sound, vol))
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > 44 {
		return path, nil
	}
	wav, err := synthesizeNotificationWAV(sound, vol)
	if err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, wav, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return path, nil
}

// playNotificationSound plays the configured built-in or custom notification
// sound at volume (0..100). System default and silent return nil immediately.
func playNotificationSound(sound, customPath string, volume int) error {
	if !app.UsesCustomNotificationSound(sound) {
		return nil
	}
	vol := app.ClampNotificationVolume(volume)
	if vol <= 0 {
		return nil
	}
	var path string
	var preScaled bool
	if sound == app.NotificationSoundCustom {
		if err := app.ValidateCustomSoundPath(customPath); err != nil {
			return err
		}
		path = filepath.Clean(strings.TrimSpace(customPath))
	} else {
		// On macOS, afplay handles -v cleanly so cache a single 100% file;
		// on Windows/Linux, bake volume into the cached WAV so SoundPlayer/aplay honor volume.
		cacheVol := vol
		preScaled = true
		if runtime.GOOS == "darwin" {
			cacheVol = 100
			preScaled = false
		}
		p, err := cachedBuiltInSoundPath(sound, cacheVol)
		if err != nil {
			return err
		}
		path = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		gain := strconv.FormatFloat(float64(vol)/100.0, 'f', 2, 64)
		return exec.CommandContext(ctx, "/usr/bin/afplay", "-v", gain, path).Run()
	case "windows":
		return playSoundWindows(ctx, path, vol, preScaled)
	case "linux":
		return playSoundLinux(ctx, path, vol, preScaled)
	default:
		return nil
	}
}

func playSoundWindows(ctx context.Context, path string, volume int, preScaled bool) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".wav" {
		playPath := path
		if !preScaled && volume < 100 {
			if raw, err := os.ReadFile(path); err == nil {
				if scaled, ok := scaleWAVVolume(raw, volume); ok {
					if f, err := os.CreateTemp("", "alcove-sound-*.wav"); err == nil {
						_, werr := f.Write(scaled)
						_ = f.Close()
						if werr == nil {
							playPath = f.Name()
							defer os.Remove(playPath)
						} else {
							_ = os.Remove(f.Name())
						}
					}
				}
			}
		}
		cmd := exec.CommandContext(ctx, "powershell.exe",
			"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
			"-Command", `[System.Media.SoundPlayer]::new($env:ALCOVE_SOUND_PATH).PlaySync()`,
		)
		cmd.Env = append(os.Environ(), "ALCOVE_SOUND_PATH="+playPath)
		hideWindow(cmd)
		return cmd.Run()
	}
	script := `
Add-Type -AssemblyName PresentationCore
$player = New-Object System.Windows.Media.MediaPlayer
$player.Volume = [double]$env:ALCOVE_SOUND_VOL
$player.Open([Uri]$env:ALCOVE_SOUND_PATH)
$player.Play()
Start-Sleep -Milliseconds 1500
$player.Close()
`
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-Command", script,
	)
	gain := strconv.FormatFloat(float64(volume)/100.0, 'f', 2, 64)
	cmd.Env = append(os.Environ(),
		"ALCOVE_SOUND_PATH="+path,
		"ALCOVE_SOUND_VOL="+gain,
	)
	hideWindow(cmd)
	return cmd.Run()
}

func playSoundLinux(ctx context.Context, path string, volume int, preScaled bool) error {
	if _, err := exec.LookPath("paplay"); err == nil {
		paVol := 65536
		if !preScaled {
			paVol = int(math.Round(65536 * float64(volume) / 100.0))
		}
		return exec.CommandContext(ctx, "paplay", "--volume="+strconv.Itoa(paVol), path).Run()
	}
	if _, err := exec.LookPath("pw-play"); err == nil {
		gain := "1.00"
		if !preScaled {
			gain = strconv.FormatFloat(float64(volume)/100.0, 'f', 2, 64)
		}
		return exec.CommandContext(ctx, "pw-play", "--volume", gain, path).Run()
	}
	if strings.ToLower(filepath.Ext(path)) == ".wav" {
		if _, err := exec.LookPath("aplay"); err == nil {
			return exec.CommandContext(ctx, "aplay", "-q", path).Run()
		}
	}
	if _, err := exec.LookPath("ffplay"); err == nil {
		v := 100
		if !preScaled {
			v = volume
		}
		return exec.CommandContext(ctx, "ffplay", "-nodisp", "-autoexit", "-loglevel", "quiet", "-volume", strconv.Itoa(v), path).Run()
	}
	return errors.New("未找到可用的音频播放程序")
}
