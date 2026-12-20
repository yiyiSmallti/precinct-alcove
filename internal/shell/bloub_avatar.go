package shell

import (
	"embed"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

// Bloub Flat assets are generated from @meowsora/bloub v0.1.3. The source
// package is MIT licensed and its license is kept beside these SVG assets.
// They are sampled state frames so the native MyGo renderer can play the
// library's visual language without embedding a React/WebView surface.
//
//go:embed bloub-assets/*.svg
var bloubAssets embed.FS

var bloubSVGCache struct {
	sync.Mutex
	items map[string]*ui.SVG
}

type bloubState string

const (
	bloubIdle     bloubState = "idle"
	bloubThinking bloubState = "thinking"
	bloubNotify   bloubState = "notify"
)

func bloubStateForMood(m faceMood) bloubState {
	switch m {
	case faceWork:
		return bloubThinking
	case faceWait, faceFail:
		return bloubNotify
	default:
		return bloubIdle
	}
}

func bloubCycleDuration(state bloubState) time.Duration {
	switch state {
	case bloubThinking:
		return 2600 * time.Millisecond
	case bloubNotify:
		return 2200 * time.Millisecond
	default:
		return 2400 * time.Millisecond
	}
}

// bloubColor maps Alcove's persisted stone palette to Bloub's Flat palette.
// The shape is intentionally shared in this first pass so the Bot list reads
// as one family while color still keeps each Bot recognizable.
func bloubColor(f stoneface.Face) string {
	switch f.Colour {
	case "granite":
		return "#a3a3a3"
	case "obsidian":
		return "#0a0a0c"
	case "jade":
		return "#3ecf8e"
	case "aqua":
		return "#2fbfa0"
	case "lapis":
		return "#3b93f0"
	case "amethyst":
		return "#8b5cf6"
	case "rose":
		return "#e152b0"
	case "amber":
		return "#f0b429"
	case "ochre":
		return "#f08a24"
	default:
		return "#3b93f0"
	}
}

func bloubSVG(state bloubState, frame int, color, paper string) *ui.SVG {
	key := string(state) + "|" + strconv.Itoa(frame) + "|" + color + "|" + paper
	bloubSVGCache.Lock()
	defer bloubSVGCache.Unlock()
	if bloubSVGCache.items == nil {
		bloubSVGCache.items = map[string]*ui.SVG{}
	}
	if svg := bloubSVGCache.items[key]; svg != nil {
		return svg
	}
	raw, err := bloubAssets.ReadFile("bloub-assets/" + string(state) + "-" + strconv.Itoa(frame) + ".svg")
	if err != nil {
		return nil
	}
	asset := strings.ReplaceAll(string(raw), "#3b93f0", color)
	asset = strings.ReplaceAll(asset, "#f9f9f9", paper)
	svg := ui.MustParseSVG([]byte(asset))
	bloubSVGCache.items[key] = svg
	return svg
}

func (s *Shell) bloubFace(c *ui.Context, ct app.Contact, f stoneface.Face, mood faceMood, size float32) {
	state := bloubStateForMood(mood)
	still := s.faces.still || c.Preferences().ReduceMotion || s.settings.Appearance.ReduceMotion
	duration := bloubCycleDuration(state)
	frame := 0
	wait := time.Duration(0)
	if !still {
		step := duration / 8
		phase := time.Duration(faceSeed(ct.ID) % uint64(duration.Nanoseconds()))
		elapsed := time.Duration((time.Now().UnixNano() + int64(phase)) % duration.Nanoseconds())
		frame = int(elapsed / step)
		wait = step - elapsed%step
		c.After(wait)
	}
	paper := "#f9f9f9"
	if c.Theme().Dark {
		paper = "#161b1f"
	}
	face := bloubSVG(state, frame, bloubColor(f), paper)
	if face == nil {
		s.stoneFace(c, f, mood, ct.ID, size)
		return
	}
	ui.Box(c).Size(size, size).Radius(size / 2).Clip().Shrink(0).Children(func() {
		// Image keeps Bloub's own fills and masks. Icon intentionally
		// recolors SVG artwork with the surrounding text color.
		ui.Image(c, face).Size(size, size)
	})
}
