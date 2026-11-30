package shell

import (
	"embed"
	"strings"

	"github.com/egoist/mygo/ui"
)

//go:embed market-logos/*.png
var marketLogoFiles embed.FS

var marketLogos = func() map[string]*ui.Bitmap {
	names := []string{"github", "gitlab", "feishu", "wecom", "tmeet", "dingtalk"}
	logos := make(map[string]*ui.Bitmap, len(names))
	for _, name := range names {
		data, err := marketLogoFiles.ReadFile("market-logos/" + name + ".png")
		if err != nil {
			panic(err)
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			panic(err)
		}
		logos["@precinct/"+name+"-cli"] = bitmap
	}
	return logos
}()

// Dovetail puts the package name on the first caption line for every card,
// including installed packages whose cards have no install action.
func marketCardPackage(plugin, page, caption string) string {
	if plugin != "@precinct/dovetail" || page != "market" {
		return ""
	}
	name, _, _ := strings.Cut(caption, "\n")
	return name
}

func drawPluginLogo(c *ui.Context, name string, size float32) bool {
	logo := marketLogos[name]
	if logo == nil {
		return false
	}
	ui.Row(c).Size(size, size).Shrink(0).Radius(size/4).
		Background(ui.RGB(255, 255, 255)).Border(1, c.Theme().Border).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Image(c, logo).Fit(ui.Contain).Size(size*0.75, size*0.75)
	})
	return true
}
