package mesh

// ScreenDisplay describes one physical/virtual display on the host.
type ScreenDisplay struct {
	ID     uint32 `json:"id"`
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Main   bool   `json:"main,omitempty"`
}

// ScreenPermissions reports whether macOS Screen Recording and Accessibility
// permissions are granted on the host.
type ScreenPermissions struct {
	ScreenRecording bool `json:"screenRecording"`
	Accessibility   bool `json:"accessibility"`
}

// ScreenListResponse is returned by MethodScreenList.
type ScreenListResponse struct {
	ScreenRelay *ScreenRelayOffer `json:"screenRelay,omitempty"`
	Supported   bool              `json:"supported"`
	Displays    []ScreenDisplay   `json:"displays"`
	Permissions ScreenPermissions `json:"permissions"`
	Reason      string            `json:"reason,omitempty"`
}

// ScreenStartRequest is sent to MethodScreenStart.
type ScreenStartRequest struct {
	FrameFeedback bool   `json:"frameFeedback,omitempty"`
	DisplayID     uint32 `json:"displayId,omitempty"`
	MaxWidth      int    `json:"maxWidth,omitempty"`
	FPS           int    `json:"fps,omitempty"`
	BitrateKbps   int    `json:"bitrateKbps,omitempty"`
	Audio         bool   `json:"audio"`
	LocalCursor   bool   `json:"localCursor,omitempty"` // viewer can draw its own pointer
}

// ScreenStartResponse is returned by MethodScreenStart.
type ScreenStartResponse struct {
	OrderedInput bool              `json:"orderedInput,omitempty"`
	DisplayID    uint32            `json:"displayId"`
	Width        int               `json:"width"`
	Height       int               `json:"height"`
	FPS          int               `json:"fps"`
	LocalCursor  bool              `json:"localCursor,omitempty"` // capture excludes the pointer
	VideoCodec   string            `json:"videoCodec"`            // "h264"
	AudioCodec   string            `json:"audioCodec,omitempty"`
	SampleRate   int               `json:"sampleRate,omitempty"`
	Channels     int               `json:"channels,omitempty"`
	Permissions  ScreenPermissions `json:"permissions"`
}

// ScreenInputRequest is sent to MethodScreenInput.
// Coordinates X and Y are normalized to [0, 1] relative to the captured display.
type ScreenInputRequest struct {
	ProbeID   uint64  `json:"probeID,omitempty"`
	Kind      string  `json:"kind"` // "move", "leftDown", "leftUp", "rightDown", "rightUp", "scroll", "keyDown", "keyUp", "text"
	X         float64 `json:"x,omitempty"`
	Y         float64 `json:"y,omitempty"`
	DeltaX    float64 `json:"deltaX,omitempty"`
	DeltaY    float64 `json:"deltaY,omitempty"`
	KeyCode   uint16  `json:"keyCode,omitempty"`
	Modifiers uint32  `json:"modifiers,omitempty"` // bitmask: 1=shift, 2=ctrl, 4=alt/opt, 8=cmd/meta
	Text      string  `json:"text,omitempty"`
}

// ScreenVideoPush carries one encoded H.264 access unit (length-prefixed AVCC
// or Annex-B NALUs; SPS/PPS are included on keyframes) pushed via NotifyScreenVideo.
type ScreenVideoPush struct {
	ProbeID     uint64 `json:"probeID,omitempty"`
	RoundTripMs int64  `json:"roundTripMs,omitempty"`
	Seq         uint64 `json:"seq"`
	PTSUs       int64  `json:"ptsUs"`
	Keyframe    bool   `json:"keyframe,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	SPS         []byte `json:"sps,omitempty"`
	PPS         []byte `json:"pps,omitempty"`
	Data        []byte `json:"data"`
}

// ScreenAudioPush carries one encoded AAC-LC frame with matching PTS pushed
// via NotifyScreenAudio for A/V sync.
type ScreenAudioPush struct {
	Seq        uint64 `json:"seq"`
	PTSUs      int64  `json:"ptsUs"`
	SampleRate int    `json:"sampleRate,omitempty"`
	Channels   int    `json:"channels,omitempty"`
	Data       []byte `json:"data"`
}

// ScreenStatePush notifies the viewer of stream status changes or errors.
type ScreenStatePush struct {
	Running     bool              `json:"running"`
	Error       string            `json:"error,omitempty"`
	Permissions ScreenPermissions `json:"permissions,omitempty"`
}

// ScreenRoute binds media to the requesting connection. A phone may have a
// second, slower connection open during a switch from relay to direct.
type ScreenRoute struct {
	FastRelay bool
	Busy      func() bool
	Send      func(string, any)
}

func (m *Manager) ScreenRoute(deviceID string, connID uint64) ScreenRoute {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.inbound[deviceID] {
		if s.rpc.ID() == connID && s.canStreamScreen() {
			return ScreenRoute{FastRelay: s.transport == TransportScreenRelay, Busy: s.screenBusy, Send: s.enqueue}
		}
	}
	return ScreenRoute{}
}

func (s *inboundSession) canStreamScreen() bool {
	return s.local || s.transport == TransportDirect || s.transport == TransportPunched || s.transport == TransportScreenRelay
}

func (s *inboundSession) screenBusy() bool {
	// Bound the video backlog before committing frames to the ordered stream.
	// A queue sized for chat events would hold seconds of stale frames.
	return len(s.notifyCh) >= 6
}
