package shell

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"sort"
	"testing"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

// Both phones bundle one sheet of the desktop's resting faces. Regenerate
// after changing the artwork, palette or catalog with:
// ALCOVE_UPDATE_CONTACT_FACES=1 go test ./internal/shell -run '^TestMobileContactFaces$' -count=1
func TestMobileContactFaces(t *testing.T) {
	const path = "../../mobile/ios/AlcoveMobile/ContactFaces"
	const side, columns = 128, 10
	update := os.Getenv("ALCOVE_UPDATE_CONTACT_FACES") == "1"
	index := map[string]int{"columns": columns, "colours": len(stoneface.Colours)}
	var pictures []image.Image
	add := func(key string, drawFace func() image.Image) {
		index[key] = len(pictures)
		var pic image.Image
		if update {
			pic = drawFace()
		}
		pictures = append(pictures, pic)
	}
	var frames map[string]*image.NRGBA
	var crop image.Rectangle
	if update {
		frames, crop = plushFrames()
	}
	// The first row follows stoneface.ForID's colour order.
	for _, co := range stoneface.Colours {
		f := stoneface.Face{Shape: "pebble", Colour: co.ID}
		add("plush:"+co.ID, func() image.Image { return dyePlush(frames["idle-0"], crop, bloubColor(f)) })
		for _, sh := range stoneface.Shapes {
			index[(stoneface.Face{Shape: sh.ID, Colour: co.ID}).String()] = index["plush:"+co.ID]
		}
	}
	add(app.PlushNexoAvatar, func() image.Image { return dyePlush(frames["idle-0"], crop, "") })
	for _, name := range []string{"mason", "loom", "sky", "sage", "ink", "amber", "rose", "night"} {
		f, ok := stoneface.Parse(name)
		if !ok {
			t.Fatal(name)
		}
		index["builtin:"+name] = index[f.String()]
	}
	for _, id := range []string{bots.IndexID, "code", "maker"} {
		index["id:"+id] = index[botFaceOf(app.Contact{ID: id}).String()]
	}
	var marks []string
	for _, ag := range agents.Catalog {
		f := botFaceOf(app.Contact{ID: ag.ID, Source: bots.SourceLocalAgent})
		index[app.LocalAgentAvatarPrefix+ag.ID] = index[f.String()]
		if agentLogos[ag.ID] != nil {
			marks = append(marks, ag.ID)
		}
	}
	sort.Strings(marks)
	for _, dark := range []bool{false, true} {
		prefix, paper := "", "#f9f9f9"
		if dark {
			prefix, paper = "dark:", "#161b1f"
		}
		render := func(view func(*ui.Context)) image.Image {
			window := ui.NewTester(func(c *ui.Context) {
				theme := *c.Theme()
				theme.Background = ui.Color{}
				c.SetTheme(&theme)
				view(c)
			}, side, side)
			window.SetDark(dark)
			img := window.Image()
			if img.RGBAAt(0, 0).A != 0 {
				t.Fatalf("opaque background: %v", img.RGBAAt(0, 0))
			}
			return img
		}
		for _, sh := range stoneface.Shapes {
			for _, co := range stoneface.Colours {
				f := stoneface.Face{Shape: sh.ID, Colour: co.ID}
				add(prefix+f.Flat(), func() image.Image {
					return render(func(c *ui.Context) {
						svg := bloubSVG(bloubShape(f), bloubIdle, 0, bloubColor(f), paper)
						ui.Image(c, svg).Size(side, side)
					})
				})
			}
		}
		add(prefix+"executor", func() image.Image {
			return render(func(c *ui.Context) { builtinExecutorMark(c, side) })
		})
		for _, id := range marks {
			add(prefix+"badge:"+id, func() image.Image {
				return render(func(c *ui.Context) { agentMark(c, id, side) })
			})
		}
	}
	manifest, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	size := image.Rect(0, 0, columns*side, ((len(pictures)+columns-1)/columns)*side)
	if update {
		sheet := image.NewNRGBA(size)
		for i, img := range pictures {
			at := image.Pt(i%columns*side, i/columns*side)
			draw.CatmullRom.Scale(sheet, image.Rect(0, 0, side, side).Add(at), img, img.Bounds(), draw.Src, nil)
		}
		file, err := os.Create(path + ".png")
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(file, sheet); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".json", append(manifest, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path + ".json")
	if err != nil || string(data) != string(manifest)+"\n" {
		t.Fatal("update mobile contact faces with ALCOVE_UPDATE_CONTACT_FACES=1")
	}
	file, err := os.Open(path + ".png")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.DecodeConfig(file)
	if err != nil || img.Width != size.Dx() || img.Height != size.Dy() {
		t.Fatal("invalid mobile contact sheet")
	}
}
