package shell

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Agent logos: the mark of the user's own agent before a session that runs
// it (the sidebar, the task panel, the session's title, the agent page).
// An agent without a logo here gets a grey tile with its initial.

//go:embed agent-logos/*.png
var agentLogoFiles embed.FS

var agentLogos = func() map[string]*ui.Bitmap {
	logos := map[string]*ui.Bitmap{}
	entries, err := agentLogoFiles.ReadDir("agent-logos")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".png")
		if !ok {
			continue
		}
		data, err := agentLogoFiles.ReadFile("agent-logos/" + e.Name())
		if err != nil {
			panic(err)
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			panic(err)
		}
		logos[name] = bitmap
	}
	return logos
}()

// agentMarks are the agents' logos drawn in one ink, the size they are
// embedded, by id and ink: see agentInkLogo.
var agentMarks sync.Map

// agentInkLogo is agent id's logo in one ink: the mark's shape, not the
// brand's colours. A bot's stone and its agent's mark stand in the same row
// everywhere, and a logo in its own orange or green reads there as a sticker
// among the stones; in ink both are one family of pictures.
//
// The coverage of each pixel comes from the picture itself: of a logo drawn
// on nothing, its alpha; of one drawn on a flat ground, how far it is from
// that ground, which is the most common colour of the picture's edge.
func agentInkLogo(id string, ink ui.Color) *ui.Bitmap {
	key := id + "|" + hexOf(ink)
	if b, ok := agentMarks.Load(key); ok {
		return b.(*ui.Bitmap)
	}
	raw, err := agentLogoFiles.ReadFile("agent-logos/" + id + ".png")
	if err != nil {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	// The picture's edge: how much of it is nothing, and the ground it is
	// drawn on when it is not.
	edge, clear := 0, 0
	grounds := map[color.RGBA]int{}
	take := func(x, y int) {
		edge++
		r, g, b, a := src.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
		if a < 0x8000 {
			clear++
			return
		}
		grounds[color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}]++
	}
	for x := 0; x < w; x++ {
		take(x, 0)
		take(x, h-1)
	}
	for y := 1; y < h-1; y++ {
		take(0, y)
		take(w-1, y)
	}
	onNothing := clear*2 > edge
	var ground color.RGBA
	if !onNothing {
		for c, n := range grounds {
			if n > grounds[ground] || grounds[ground] == 0 {
				ground = c
			}
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	// The furthest a pixel here can sit from the ground (441 is the longest
	// distance in RGB), so that a pale mark and a dark one both come out
	// with their own contrast.
	far := 0.0
	cover := make([]float64, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, a := src.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			rr, gg, bb, aa := float64(r>>8), float64(g>>8), float64(b>>8), float64(a>>8)
			var d float64
			if onNothing {
				d = aa / 255
			} else {
				rr = rr*aa/255 + float64(ground.R)*(1-aa/255)
				gg = gg*aa/255 + float64(ground.G)*(1-aa/255)
				bb = bb*aa/255 + float64(ground.B)*(1-aa/255)
				d = math.Sqrt(math.Pow(rr-float64(ground.R), 2)+math.Pow(gg-float64(ground.G), 2)+math.Pow(bb-float64(ground.B), 2)) / 441
			}
			cover[y*w+x] = d
			if d > far {
				far = d
			}
		}
	}
	for i, d := range cover {
		if far > 0 {
			d = d / far
		}
		// The flat part of the ground stays clear, the mark takes the ink.
		d = math.Min(1, d/0.55)
		dst.Pix[i*4+0] = ink.R
		dst.Pix[i*4+1] = ink.G
		dst.Pix[i*4+2] = ink.B
		dst.Pix[i*4+3] = uint8(math.Round(d * 255))
	}
	bitmap := ui.NewBitmap(dst)
	agentMarks.Store(key, bitmap)
	return bitmap
}

// stoneWash is a stone's colour washed t of the way to white: the ground a
// stone draws itself on, and now a mark's tile too.
// design-value: 洗色的比例: 由调用处给出, 这里只把 alpha 补满
func stoneWash(c color.RGBA, t float32) ui.Color { return ui.RGBA(c.R, c.G, c.B, 1).Mix(white, t) }

// agentMark draws agent id's mark, size wide and tall: round, like a bot's
// stone and a person's picture, on the same pale ground, in the window's
// ink. It is the badge on the agent's stone (botFace); the agent itself is
// pictured by its stone everywhere (agentFace). A logo is not shown in its
// brand's colours anywhere.
//
// The ground is 花岗灰 washed toward white, which is how a stone gets its
// own: the tile shows around the mark instead of the mark filling it, so a
// logo and a stone standing in one row are the same kind of picture.
func agentMarkTile(c *ui.Context, size float32) (ui.Element, ui.Color) {
	// design-value: 代理头像的墨: 松烟, 在浅色的浅底上
	ink := ui.Hex(lightNeutrals.ink)
	// design-value: 代理头像的底色: 花岗灰洗到六成二白, 和石头的浅底同一族, 也比侧栏地面深一点看得出瓦片
	ground := stoneWash(stoneface.Colours[0].RGB, .62)
	if c.Theme().Dark {
		// The dark window's stones sit on a deep tint of their colour
		// (stoneface.DrawDark); a logo sits on the same, in the dark's ink.
		ink = ui.Hex(darkNeutrals.ink)
		// design-value: 深色的代理头像底: 花岗灰沉到七成八的纸, 和深色石头的底同一族
		ground = ui.RGBA(stoneface.Colours[0].RGB.R, stoneface.Colours[0].RGB.G, stoneface.Colours[0].RGB.B, 1).Mix(ui.Hex(darkNeutrals.paper), .78)
	}
	// design-value: 圆形头像: 半径是边长的一半
	return ui.Row(c).Size(size, size).Shrink(0).Radius(size / 2).Clip().Background(ground), ink
}

func agentMark(c *ui.Context, id string, size float32) {
	box, ink := agentMarkTile(c, size)
	if logo := agentInkLogo(id, ink); logo != nil {
		box.Children(func() {
			ui.Image(c, logo).Fit(ui.Cover).Size(size, size)
		})
		return
	}
	box.AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, initial(termsess.Title(id))).FontSize(size * 0.58).FontWeight(700).TextColor(ink).SingleLine()
	})
}

// builtinExecutorMark draws the built-in executor's neutral mark: the
// generic executor glyph in agentMark's round tile, never Index's face.
func builtinExecutorMark(c *ui.Context, size float32) {
	box, ink := agentMarkTile(c, size)
	box.AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Icon(c, icAgent).Size(size*0.58, size*0.58).TextColor(ink)
	})
}

// localAgent is the user's own agent a task runs, "" for none: a terminal
// session's program (not the login shell), or the agent behind a runtime
// in native mode (本机: claude-code-native runs the user's claude).
func (s *Shell) localAgent(tk *taskView) string {
	if tk == nil {
		return ""
	}
	if tk.isTerminal() {
		if p := tk.meta.Terminal.Program; p != termsess.Shell {
			return p
		}
		return ""
	}
	kind := tk.meta.RuntimeKind()
	native := false
	for _, r := range s.runtimeList() {
		if r.Kind == kind {
			native = r.Mode == "native"
			break
		}
	}
	if !native && !strings.HasSuffix(kind, "-native") {
		return ""
	}
	return agentOf(kind)
}

// agentOf is the catalog agent a runtime kind or a terminal program names,
// "" for none: claude-code, in either mode, is Claude Code's.
func agentOf(kind string) string {
	base := strings.TrimSuffix(alrt.NormalizeKind(kind), "-native")
	if base == "claude-code" {
		base = termsess.Claude
	}
	if _, ok := agents.Get(base); ok {
		return base
	}
	return ""
}
