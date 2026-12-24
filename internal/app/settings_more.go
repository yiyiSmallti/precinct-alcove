package app

import (
	"io/fs"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

// MoreOptions are the user's choices for the remaining features. Zero values are the defaults.
type MoreOptions struct {
	// Emulator is what the 模拟器 panel opens with.
	Emulator EmulatorOptions `json:"emulator,omitzero"`
	// ComputerOff turns 电脑操作 off for every workspace.
	ComputerOff bool `json:"computerOff,omitempty"`
	// HistorySkip are the agents whose sessions 历史 leaves out; HistoryDays
	// is how far back it looks when it opens, 0 for all of it.
	HistorySkip []string `json:"historySkip,omitempty"`
	HistoryDays int      `json:"historyDays,omitempty"`
	// PublishOff keeps 成果 from being published; ArchiveOff keeps finished
	// tasks' outputs from being added to it.
	PublishOff bool `json:"publishOff,omitempty"`
	ArchiveOff bool `json:"archiveOff,omitempty"`
	// AutoResults and AutoGrace are what a new automation starts with: where
	// its results go ("" is chat) and how many minutes late it may still run
	// (0 is 720).
	AutoResults string `json:"autoResults,omitempty"`
	AutoGrace   int    `json:"autoGrace,omitempty"`
	// AgentSurface is how new sessions of agents that were not set
	// themselves open: "chat", "terminal" or "" for each one's own default.
	AgentSurface string `json:"agentSurface,omitempty"`
	// AgentAutoUpdate updates every managed agent by itself, not only the
	// ones set to.
	AgentAutoUpdate bool `json:"agentAutoUpdate,omitempty"`
	// CacheTimer is how many minutes Claude's prompt cache lasts, for the
	// countdown in the status bar; 0 is no countdown.
	CacheTimer int `json:"cacheTimer,omitempty"`
	// HTTP1 keeps Alcove's own requests on HTTP/1.1 from the next start on.
	HTTP1 bool `json:"http1,omitempty"`
	// PairInterface is the network interface pairing codes name, "" for all;
	// PairAddress is one more address (host or host:port) they give.
	PairInterface string `json:"pairInterface,omitempty"`
	PairAddress   string `json:"pairAddress,omitempty"`
}

// EmulatorOptions are the 模拟器 panel's.
type EmulatorOptions struct {
	// Platform is the one shown first; Device the id of the device the
	// panel connects to by itself, with Name to show while it is not there.
	Platform string `json:"platform,omitempty"`
	Device   string `json:"device,omitempty"`
	Name     string `json:"name,omitempty"`
	// AndroidSDK is the SDK's folder when it is not found by itself.
	AndroidSDK string `json:"androidSDK,omitempty"`
}

// applyMore puts the options into effect that other packages hold.
func (a *App) applyMore(o MoreOptions) {
	emulator.SetAndroidSDK(o.Emulator.AndroidSDK)
	if o.ComputerOff {
		a.closeComputers()
	}
	if a.Mesh != nil {
		// An address that cannot be used is refused where it is typed.
		_ = a.Mesh.SetPairing(o.PairInterface, o.PairAddress)
	}
}

// startMore does what only the start can: requests already made keep the
// protocol of their connections.
func startMore(o MoreOptions) { netproxy.UseHTTP1(o.HTTP1) }

// closeComputers ends 电脑操作 in every workspace, with its grants.
func (a *App) closeComputers() {
	a.computer.mu.Lock()
	var open []string
	for ws := range a.computer.workspaces {
		open = append(open, ws)
	}
	a.computer.mu.Unlock()
	for _, ws := range open {
		a.EnableComputer(ws, false)
	}
}

// ChatHistoryBytes is the room conversations take on this computer.
func (a *App) ChatHistoryBytes() (n int64) {
	for _, dir := range []string{a.Layout.Transcripts(), filepath.Join(a.Layout.IndexHome(), "sessions"), filepath.Join(a.Layout.Root, isolatedState)} {
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					n += info.Size()
				}
			}
			return nil
		})
	}
	return n
}

// DiskSpace is the space free for this user where Alcove keeps its data,
// and the disk's size; zeros when it cannot be told.
func (a *App) DiskSpace() (free, total uint64) { return diskSpace(a.Layout.Root) }
