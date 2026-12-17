package speech

import (
	"encoding/binary"
	"errors"
	"math"
)

// EncodeWAV encodes 16-bit signed little-endian mono PCM samples (at sampleRate Hz)
// into a standard RIFF/WAVE byte slice in memory.
func EncodeWAV(pcm []int16, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = SampleRate
	}
	dataSize := len(pcm) * 2
	buf := make([]byte, 44+dataSize)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")

	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(buf[22:24], Channels)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	byteRate := sampleRate * Channels * (BitsPerSample / 8)
	binary.LittleEndian.PutUint32(buf[28:32], uint32(byteRate))
	blockAlign := Channels * (BitsPerSample / 8)
	binary.LittleEndian.PutUint16(buf[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:36], BitsPerSample)

	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))

	off := 44
	for _, s := range pcm {
		binary.LittleEndian.PutUint16(buf[off:off+2], uint16(s))
		off += 2
	}
	return buf
}

// DecodePCM16LE converts raw little-endian 16-bit signed PCM bytes into int16 samples.
func DecodePCM16LE(raw []byte) []int16 {
	n := len(raw) / 2
	out := make([]int16, n)
	for i := range n {
		out[i] = int16(binary.LittleEndian.Uint16(raw[i*2 : i*2+2]))
	}
	return out
}

// ValidateAudio verifies a recording has audible samples before transcription.
func ValidateAudio(pcm []int16) error {
	if len(pcm) < SampleRate/5 { // < 200ms
		return errors.New("录音时间太短，没有录到有效语音")
	}
	peak := 0
	for _, s := range pcm {
		peak = max(peak, int(s), -int(s))
	}
	// A muted or blocked microphone delivers (near) zeros, from which
	// recognizers make words up.
	if peak < 64 {
		return errors.New("没有录到声音，请检查麦克风是否静音，以及系统是否允许 Alcove 使用麦克风")
	}
	return nil
}

// Meter tracks smoothed microphone RMS, peak, adaptive noise floor and clipping.
type Meter struct {
	noiseFloor float64
	smoothed   float64
}

// NewMeter creates a speech level meter with Orca-aligned smoothing constants.
func NewMeter() *Meter {
	return &Meter{noiseFloor: 0.008}
}

// Push feeds a PCM chunk and returns the latest level snapshot.
func (m *Meter) Push(samples []int16) LevelSnapshot {
	if len(samples) == 0 {
		return LevelSnapshot{RMS: float32(m.smoothed)}
	}
	var sumSq float64
	var peak float64
	for _, s := range samples {
		v := float64(s) / 32768.0
		if av := math.Abs(v); av > peak {
			peak = av
		}
		sumSq += v * v
	}
	rms := math.Sqrt(sumSq / float64(len(samples)))

	// Adaptive noise floor drifts down quickly in silence and up slowly.
	if rms < m.noiseFloor {
		m.noiseFloor = m.noiseFloor*0.85 + rms*0.15
	} else if rms < m.noiseFloor*2.5 {
		m.noiseFloor = m.noiseFloor*0.98 + rms*0.02
	}
	if m.noiseFloor < 0.004 {
		m.noiseFloor = 0.004
	}

	// Normalize signal above noise floor into 0..1 with gentle gain.
	norm := (rms - m.noiseFloor) / 0.18
	if norm < 0 {
		norm = 0
	}
	if norm > 1 {
		norm = 1
	}

	// Fast attack (0.58), gentler decay (0.20) for natural meter motion.
	if norm > m.smoothed {
		m.smoothed = m.smoothed*0.42 + norm*0.58
	} else {
		m.smoothed = m.smoothed*0.80 + norm*0.20
	}

	speaking := m.smoothed >= 0.10 || peak >= 0.18
	clipping := peak >= 0.98
	return LevelSnapshot{
		RMS:      float32(m.smoothed),
		Peak:     float32(peak),
		Speaking: speaking,
		Clipping: clipping,
	}
}
