package appicon

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestIconMatchesTheAppsOwn(t *testing.T) {
	want, err := os.ReadFile("../../resources/icon.png")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, want) {
		t.Fatal("icon.png is not resources/icon.png; copy it again")
	}
}

func TestStylesRecolorTheIcon(t *testing.T) {
	ground := map[string]color.NRGBA{Light: {244, 242, 236, 255}, Blue: {29, 92, 153, 255}}
	for style, want := range ground {
		img, err := png.Decode(bytes.NewReader(PNG(style)))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 1024 || b.Dy() != 1024 {
			t.Fatalf("%s: %v", style, b)
		}
		got := color.NRGBAModel.Convert(img.At(512, 200)).(color.NRGBA)
		for _, d := range []int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
			if d < -3 || d > 3 {
				t.Fatalf("%s: ground %v, want %v", style, got, want)
			}
		}
	}
	if !bytes.Equal(PNG("nonsense"), original) || Known("nonsense") || !Known(Light) {
		t.Fatal("an unknown style is the default")
	}
	if b := Preview(Blue).Bounds(); b.Dx() != 128 {
		t.Fatalf("preview: %v", b)
	}
}
