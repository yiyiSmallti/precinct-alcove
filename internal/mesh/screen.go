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
	// CanPreview means a silent screen.start will not displace another viewer.
	// Older hosts ignore the preview flag and would start a full session.
	CanPreview bool `json:"canPreview,omitempty"`
	// Clipboard says MethodScreenClipboardGet and Set are answered.
	Clipboard bool `json:"clipboard,omitempty"`
	// Windows says MethodScreenWindows is answered and that a start may
	// name a WindowID; PhoneDisplay, that it may ask for the phone's shape.
	Windows      bool `json:"windows,omitempty"`
	FocusWindow  bool `json:"focusWindow,omitempty"`
	PhoneDisplay bool `json:"phoneDisplay,omitempty"`
}

// ScreenWindowsRequest opts in to a few small images only with the picker open.
// An empty request retains the original titles-only behaviour.
type ScreenWindowsRequest struct {
	Thumbnails bool `json:"thumbnails,omitempty"`
	// "apps" is the title-free dock, "switcher" lists windows on this
	// display. Empty keeps the original single-window capture picker.
	Scope string `json:"scope,omitempty"`
}

type ScreenFocusRequest struct {
	WindowID uint32 `json:"windowId,omitempty"`
	Previous bool   `json:"previous,omitempty"`
}

// ScreenWindow is one window on the host's screen.
type ScreenWindow struct {
	Icon      []byte `json:"icon,omitempty"`
	Thumbnail []byte `json:"thumbnail,omitempty"` // bounded JPEG, never persisted
	ID        uint32 `json:"id"`
	App       string `json:"app"`
	Title     string `json:"title,omitempty"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

// ScreenWindowsResponse answers MethodScreenWindows, front to back.
type ScreenWindowsResponse struct {
	Windows []ScreenWindow `json:"windows"`
}

// ScreenSource is what the picture shows. The size is in the host's points.
type ScreenSource struct {
	DisplayID    uint32 `json:"displayId"`
	WindowID     uint32 `json:"windowId,omitempty"`
	PhoneDisplay bool   `json:"phoneDisplay,omitempty"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

// ScreenCursor is a bounded PNG with the hotspot in image pixels.
type ScreenCursor struct {
	PNG []byte  `json:"png"`
	X   float64 `json:"x"`
	Y   float64 `json:"y"`
}

// ScreenPulse goes to the viewer at least every second while its picture runs, so
// it can tell a still screen from a picture that got stuck.
type ScreenPulse struct {
	Cursor    *ScreenCursor `json:"cursor,omitempty"`
	InputAck  uint64        `json:"inputAck,omitempty"`  // last numbered input processed by the Mac helper
	KeyLayout string        `json:"keyLayout,omitempty"` // browser, terminal, or general. No app name or URL.
	// Seq is the last video frame sent before this.
	Seq    uint64 `json:"seq"`
	Asleep bool   `json:"asleep,omitempty"` // the display is
}

// ScreenStartRequest is sent to MethodScreenStart.
type ScreenStartRequest struct {
	Preview       bool   `json:"preview,omitempty"` // silent, input disabled, does not take a screen from another viewer
	FrameFeedback bool   `json:"frameFeedback,omitempty"`
	DisplayID     uint32 `json:"displayId,omitempty"`
	MaxWidth      int    `json:"maxWidth,omitempty"`
	FPS           int    `json:"fps,omitempty"`
	BitrateKbps   int    `json:"bitrateKbps,omitempty"`
	Audio         bool   `json:"audio"`
	LocalCursor   bool   `json:"localCursor,omitempty"` // viewer can draw its own pointer
	// MaxKbps is as high as the bitrate may go, however clear the link. 0:
	// no such limit.
	MaxKbps int `json:"maxKbps,omitempty"`
	// WindowID shows one window alone.
	WindowID uint32 `json:"windowId,omitempty"`
	// FitWidth and FitHeight are the viewer's room for the picture, in
	// points. With them the window takes that shape for as long as it is
	// watched; without a window, a display of that shape is made for it.
	FitWidth  int  `json:"fitWidth,omitempty"`
	FitHeight int  `json:"fitHeight,omitempty"`
	Pulse     bool `json:"pulse,omitempty"` // send ScreenPulse
}

// ScreenStartResponse is returned by MethodScreenStart.
type ScreenStartResponse struct {
	InputFeedback bool              `json:"inputFeedback,omitempty"`
	OrderedInput  bool              `json:"orderedInput,omitempty"`
	DisplayID     uint32            `json:"displayId"`
	Width         int               `json:"width"`
	Height        int               `json:"height"`
	FPS           int               `json:"fps"`
	LocalCursor   bool              `json:"localCursor,omitempty"` // capture excludes the pointer
	VideoCodec    string            `json:"videoCodec"`            // "h264"
	AudioCodec    string            `json:"audioCodec,omitempty"`
	SampleRate    int               `json:"sampleRate,omitempty"`
	Channels      int               `json:"channels,omitempty"`
	Permissions   ScreenPermissions `json:"permissions"`
	Clipboard     bool              `json:"clipboard,omitempty"` // as in ScreenListResponse
	Source        *ScreenSource     `json:"source,omitempty"`
	Note          string            `json:"note,omitempty"` // for the person: why Source is not what was asked for
}

// MaxScreenClipboard bounds the clipboard text sent either way, in bytes.
const MaxScreenClipboard = 256 << 10

// ScreenClipboard is the host's clipboard as plain text, answering
// MethodScreenClipboardGet, and with Text alone the parameter of
// MethodScreenClipboardSet. It goes over only when the viewer asks.
type ScreenClipboard struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
	// Concealed: a password manager marked it, so it is not told.
	Concealed bool `json:"concealed,omitempty"`
}

// ScreenInputRequest is sent to MethodScreenInput.
// Coordinates X and Y are normalized to [0, 1] relative to the captured display.
type ScreenInputRequest struct {
	InputID   uint64  `json:"inputID,omitempty"`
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
// Running with a Source: the picture goes on, but of something else.
type ScreenStatePush struct {
	Running     bool              `json:"running"`
	Error       string            `json:"error,omitempty"`
	Permissions ScreenPermissions `json:"permissions,omitempty"`
	Source      *ScreenSource     `json:"source,omitempty"`
	Note        string            `json:"note,omitempty"`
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
