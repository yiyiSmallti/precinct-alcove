package shell

import (
	"encoding/binary"
	"os"
	"time"
)

type notificationWAVInfo struct {
	audioFmt   uint16
	channels   uint16
	bits       uint16
	sampleRate uint32
	blockAlign uint16
	dataSize   int
	hasFmt     bool
	hasData    bool
}

// parseNotificationWAV reads the fmt and data chunks of a RIFF/WAVE payload.
func parseNotificationWAV(data []byte) (notificationWAVInfo, bool) {
	var w notificationWAVInfo
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return w, false
	}
	for offset := 12; offset+8 <= len(data); {
		id := string(data[offset : offset+4])
		sz := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		body := offset + 8
		if sz < 0 || sz > len(data)-body {
			break
		}
		switch id {
		case "fmt ":
			if sz >= 16 {
				w.audioFmt = binary.LittleEndian.Uint16(data[body : body+2])
				w.channels = binary.LittleEndian.Uint16(data[body+2 : body+4])
				w.sampleRate = binary.LittleEndian.Uint32(data[body+4 : body+8])
				w.blockAlign = binary.LittleEndian.Uint16(data[body+12 : body+14])
				w.bits = binary.LittleEndian.Uint16(data[body+14 : body+16])
				w.hasFmt = true
			}
		case "data":
			w.dataSize = sz
			w.hasData = true
		}
		offset = body + sz
		if sz%2 == 1 {
			offset++
		}
	}
	return w, w.hasFmt && w.hasData
}

// wavIsPCM16 reports whether a WAV payload is 16-bit PCM, the only format
// Windows SoundPlayer decodes.
func wavIsPCM16(data []byte) bool {
	w, ok := parseNotificationWAV(data)
	return ok && w.audioFmt == 1 && w.bits == 16 && w.blockAlign > 0
}

// wavDuration returns the playing time of a WAV payload.
func wavDuration(data []byte) (time.Duration, bool) {
	w, ok := parseNotificationWAV(data)
	if !ok || w.dataSize <= 0 {
		return 0, false
	}
	frameBytes := int(w.blockAlign)
	if frameBytes <= 0 && w.channels > 0 && w.bits > 0 {
		frameBytes = int(w.channels) * int((w.bits+7)/8)
	}
	if w.sampleRate == 0 || frameBytes <= 0 {
		return 0, false
	}
	frames := float64(w.dataSize) / float64(frameBytes)
	return time.Duration(frames / float64(w.sampleRate) * float64(time.Second)), true
}

// notificationSoundPlaybackTimeout bounds a real notification sound: it
// follows the WAV's length with a 30-second cap.
func notificationSoundPlaybackTimeout(path string) time.Duration {
	return notificationSoundPlaybackTimeoutLimit(path, notificationSoundMaxTimeout)
}

// notificationSoundPreviewTimeout bounds a preview to 10 seconds.
func notificationSoundPreviewTimeout(path string) time.Duration {
	return notificationSoundPlaybackTimeoutLimit(path, notificationPreviewMaxTimeout)
}

func notificationSoundPlaybackTimeoutLimit(path string, limit time.Duration) time.Duration {
	raw, err := os.ReadFile(path)
	if err != nil {
		return min(notificationSoundMinTimeout, limit)
	}
	d, ok := wavDuration(raw)
	if !ok {
		d = limit
	}
	d += 5 * time.Second
	if d < notificationSoundMinTimeout {
		d = notificationSoundMinTimeout
	}
	if d > limit {
		d = limit
	}
	return d
}
