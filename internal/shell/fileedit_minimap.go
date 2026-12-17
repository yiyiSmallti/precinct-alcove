package shell

import (
	"image"
	"image/color"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	miniMapW    = 80 // its width, one DIP to a column of the text
	miniLineH   = 2  // a line's height, the lower half of it empty
	miniWarmup  = 200
	miniLineMax = 2000 // bytes of a line read for its colours
	// miniPause is the least between two pictures while the text changes.
	miniPause = 120 * time.Millisecond
)

// miniMap is the small view of a file beside its text. Only the lines around
// those it shows are ever drawn, off the UI thread, so that its cost does not
// grow with the file.
type miniMap struct {
	pic    *ui.Bitmap
	of     miniKey
	busy   bool
	drawn  time.Time
	height float32 // of the pane, in the last frame
	// A drag of the box: where it began, and the editor's scroll then.
	dragging bool
	dragY    float32
	dragFrom float64
}

// miniKey is what a picture is of.
type miniKey struct {
	version     uint64
	first, rows int
	theme       *editor.Theme
	lang        *editor.Language
}

// miniLayout is where things are in a minimap h high.
type miniLayout struct {
	lines int     // in the file
	fit   int     // that fit in the pane
	top   float64 // the first one shown
	// The box over the lines the editor shows.
	boxY, boxH float32
	// run is how far the box can go.
	run float32
}

func miniLayoutOf(lines, first, last int, h float32) miniLayout {
	m := miniLayout{lines: lines, fit: max(1, int(h/miniLineH))}
	seen := min(max(1, last-first+1), lines)
	if rest := lines - seen; rest > 0 && lines > m.fit {
		m.top = float64(lines-m.fit) * min(1, float64(first)/float64(rest))
	}
	m.boxH = min(h, float32(seen*miniLineH))
	m.boxY = float32(float64(first)-m.top) * miniLineH
	m.run = min(h, float32(lines*miniLineH)) - m.boxH
	return m
}

// miniSpan is which lines to draw so that those from top on show, and the
// view can move by a pane's height either way before others are needed.
func miniSpan(m miniLayout) (first, rows int) {
	step := max(m.fit, 100)
	first = max(0, (int(m.top)/step-1)*step)
	return first, min(m.lines-first, 4*step)
}

// miniRoom is the least the text keeps beside the small view.
const miniRoom = 240

// minimapView shows the whole file small at the right of its text, in a panel
// w wide, where that leaves room for the text.
func (s *Shell) minimapView(c *ui.Context, pal *palette, e *fileEdit, w float32) {
	if !s.ownSettings().Editor.Minimap || e.tight || e.long || e.st.Theme == nil {
		return
	}
	if e.outlineOpen {
		w -= 220
	}
	w -= miniMapW
	if e.mdSplit && e.mdView != nil {
		w /= 2
	}
	if w < miniRoom {
		return
	}
	m := &e.mini
	pane := ui.Box(c).Key("editor-minimap").Width(miniMapW).Shrink(0).Background(pal.content).
		BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Label(tx("代码缩略图")).Clip()
	if h := pane.LayoutBounds().H; h > 0 {
		m.height = h
	} else {
		c.After(0)
	}
	first, last := e.st.VisibleLines()
	at := miniLayoutOf(e.buf.LineCount(), first, last, m.height)
	from, rows := miniSpan(at)
	want := miniKey{e.buf.Version(), from, rows, e.st.Theme, e.buf.Language()}
	if m.height > 0 && m.of != want && !m.busy {
		if wait := miniPause - time.Since(m.drawn); wait > 0 && m.pic != nil && m.of.first == want.first {
			c.After(wait)
		} else {
			m.busy = true
			snap, font := e.buf.Snapshot(), c.Theme().Text
			var img *image.NRGBA
			s.aside(func() { img = drawMiniMap(snap, want, font) }, func() {
				m.busy, m.drawn, m.of = false, time.Now(), want
				m.pic = ui.NewBitmap(img).Pixelated()
			})
		}
	}
	pane.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			if ev.Y < at.boxY || ev.Y > at.boxY+at.boxH {
				line := min(at.lines-1, int(at.top)+int(ev.Y/miniLineH))
				view := e.st.LineTop(last+1) - e.st.LineTop(first)
				e.st.SetScrollY(max(0, e.st.LineTop(line)-view/2))
			}
			m.dragging, m.dragY, m.dragFrom = true, ev.Y, e.st.ScrollY()
		case ui.InputPointerMove:
			if !m.dragging || at.run <= 0 {
				return m.dragging
			}
			whole := e.st.LineTop(max(0, at.lines-(last-first+1)))
			e.st.SetScrollY(max(0, m.dragFrom+float64((ev.Y-m.dragY)/at.run)*whole))
		case ui.InputPointerUp:
			m.dragging = false
		case ui.InputScroll:
			e.st.SetScrollY(max(0, e.st.ScrollY()+float64(ev.DY)))
		default:
			return false
		}
		c.Invalidate()
		return true
	})
	box := pal.hover
	pane.Draw(func(p *ui.Painter, r ui.Rect) {
		if m.pic != nil {
			y := r.Y + float32(float64(m.of.first)-at.top)*miniLineH
			h := float32(m.of.rows * miniLineH)
			p.ImageRegion(m.pic, ui.Rect{W: miniMapW, H: h}, ui.Rect{X: r.X, Y: y, W: miniMapW, H: h}, ui.ImageOptions{})
		}
		p.Fill(ui.Rect{X: r.X, Y: r.Y + at.boxY, W: r.W, H: max(at.boxH, 2*miniLineH)}, box, 0)
	})
}

// drawMiniMap draws the lines of key, a pixel to a column.
func drawMiniMap(snap editor.Snapshot, key miniKey, text ui.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, miniMapW, max(1, key.rows)*miniLineH))
	if c := key.theme.Text; c != (ui.Color{}) {
		text = c
	}
	var tok editor.Tokenizer
	tab := 4
	if key.lang != nil {
		tok = key.lang.Tokenizer
		if key.lang.TabSize > 0 {
			tab = key.lang.TabSize
		}
	}
	var state uint64
	var tokens []editor.Token
	for i := max(0, key.first-miniWarmup); i < key.first+key.rows && i < snap.LineCount(); i++ {
		line := snap.Line(i)
		if len(line) > miniLineMax {
			line = line[:miniLineMax]
		}
		tokens = tokens[:0]
		if tok != nil {
			tokens, state = tok.Tokenize(line, state, tokens)
		}
		if i < key.first {
			continue
		}
		col, t := 0, 0
		for at, r := range line {
			if col >= miniMapW {
				break
			}
			for t < len(tokens) && tokens[t].End <= at {
				t++
			}
			switch {
			case r == '\t':
				col += tab - col%tab
				continue
			case r == ' ':
				col++
				continue
			}
			ink := text
			if t < len(tokens) {
				if c := key.theme.Tokens[tokens[t].Kind].Color; c != (ui.Color{}) {
					ink = c
				}
			}
			wide := 1
			if r >= 0x1100 {
				wide = 2
			}
			for ; wide > 0 && col < miniMapW; wide-- {
				img.SetNRGBA(col, (i-key.first)*miniLineH, miniInk(ink))
				col++
			}
		}
	}
	return img
}

// miniInk is a letter's colour as a dot, which must not be as strong as the
// text it stands for.
func miniInk(c ui.Color) color.NRGBA {
	return color.NRGBA{R: c.R, G: c.G, B: c.B, A: uint8(int(c.A) * 3 / 4)}
}
