package screen

import (
	"log"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Probe a few real video frames per second. The phone echoes only the ID
// after receiving the frame. Both timestamps come from the Mac's monotonic
// clock and include queues beyond the local socket, but not display time.
type frameProbe struct {
	id   uint64
	sent time.Time
}

type frameFeedback struct {
	probes                        [32]frameProbe
	lastSent, lastChange, lastLog time.Time
	lastAck                       uint64
	best, latest                  time.Duration
	low, high                     int
	rate, ceiling                 int
}

const feedbackMaxKbps = 20_000

func newFrameFeedback(req mesh.ScreenStartRequest, relay bool) *frameFeedback {
	if !req.FrameFeedback || req.BitrateKbps < abrMinKbps || req.BitrateKbps > 4000 {
		return nil
	}
	// It starts at BitrateKbps and may rise to MaxKbps while the link is clear.
	f := &frameFeedback{rate: req.BitrateKbps, ceiling: max(req.BitrateKbps, min(req.MaxKbps, feedbackMaxKbps))}
	if relay {
		f.rate = min(2400, f.rate)
	}
	return f
}

func (m *Manager) markVideo(f *frameFeedback, v *mesh.ScreenVideoPush, now time.Time) {
	if f == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.feedback != f || !m.streaming || now.Sub(f.lastSent) < 150*time.Millisecond {
		return
	}
	m.probeID++
	v.ProbeID = m.probeID
	f.probes[v.ProbeID%uint64(len(f.probes))] = frameProbe{v.ProbeID, now}
	f.lastSent = now
	if f.latest > 0 {
		v.RoundTripMs = max(1, f.latest.Milliseconds())
	}
}

// Respond to sustained queuing above the path's baseline, not just distance.
// Use hysteresis and a slow recovery to avoid oscillation after a keyframe.
func (f *frameFeedback) acknowledge(id uint64, now time.Time) (accepted, changed bool) {
	p := f.probes[id%uint64(len(f.probes))]
	if id <= f.lastAck || p.id != id || !now.After(p.sent) {
		return false, false
	}
	f.lastAck = id
	rtt := now.Sub(p.sent)
	f.latest = rtt
	if f.best == 0 || rtt < f.best {
		f.best = rtt
	}
	extra := rtt - f.best
	prev := f.rate
	switch {
	case extra >= 65*time.Millisecond:
		f.low = 0
		f.high++
		if f.high >= 2 && now.Sub(f.lastChange) >= 500*time.Millisecond {
			f.rate = max(abrMinKbps, f.rate*2/3)
			f.high = 0
		}
	case extra <= 25*time.Millisecond:
		f.high = 0
		f.low++
		if f.low >= 10 && now.Sub(f.lastChange) >= 1500*time.Millisecond {
			f.rate = min(f.ceiling, f.rate+max(200, f.rate/8))
			f.low = 0
		}
	default:
		f.high, f.low = 0, 0
	}
	if f.rate != prev {
		f.lastChange = now
	}
	return true, f.rate != prev
}

func (m *Manager) frameAckLocked(id uint64, now time.Time) error {
	f := m.feedback
	if f == nil {
		return nil
	}
	ok, changed := f.acknowledge(id, now)
	if !ok {
		return nil
	}
	if changed || now.Sub(f.lastLog) >= 5*time.Second {
		log.Printf("screen: video round trip=%dms minimum=%dms target=%dkbps", f.latest.Milliseconds(), f.best.Milliseconds(), f.rate)
		f.lastLog = now
	}
	if changed {
		return m.sendCmdLocked(map[string]any{"cmd": "setBitrate", "bitrateKbps": f.rate})
	}
	return nil
}
