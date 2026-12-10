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
func marketCardLogo(plugin, page, caption string) *ui.Bitmap {
	if plugin != "@precinct/dovetail" || page != "market" {
		return nil
	}
	name, _, _ := strings.Cut(caption, "\n")
	return marketLogos[name]
}

func pluginLogoTile(c *ui.Context, logo *ui.Bitmap, size float32) {
	ui.Row(c).Size(size, size).Shrink(0).Radius(size/4).
		Background(ui.RGB(255, 255, 255)).Border(1, c.Theme().Border).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Image(c, logo).Fit(ui.Contain).Size(size*0.75, size*0.75)
	})
}

// marketGroup is a heading of the market page and the cards under it.
type marketGroup struct {
	title, about string
	cards        []int
}

// marketGroups sorts the market's cards (indices into sections) by what
// the user can do with each: update, install, nothing (installed), or not
// yet (needs a newer Alcove). nil for any other plugin's page.
func marketGroups(plugin, page string, sections []settingsSection, cards []int) []marketGroup {
	if plugin != "@precinct/dovetail" || page != "market" {
		return nil
	}
	gs := []marketGroup{
		{title: "有更新", about: "装着的插件有新版本"},
		{title: "可以安装", about: "还没装的插件"},
		{title: "已安装"},
		{title: "需要更新 Alcove", about: "这些插件要新版 Alcove 才能装"},
	}
	for _, i := range cards {
		sec := sections[i]
		g := 1
		switch {
		case marketButton(sec, "更新"):
			g = 0
		case marketButton(sec, "安装"):
			g = 1
		case strings.Contains(sec.Caption, "需要更新 Alcove"):
			g = 3
		case strings.Contains(sec.Caption, "已安装"):
			g = 2
		}
		gs[g].cards = append(gs[g].cards, i)
	}
	return gs
}

// marketButton reports whether a card offers a button labelled label.
func marketButton(sec settingsSection, label string) bool {
	for _, fd := range sec.Fields {
		if fd.Type == "button" && fd.Label == label {
			return true
		}
	}
	return false
}

// marketIndexError reports whether the market page says the index could not
// be read because the index is newer than the installed market plugin knows
// (its schemaVersion).
func marketIndexError(page settingsPage) bool {
	for _, sec := range page.Sections {
		if indexReadFailed(sec.Description) {
			return true
		}
		for _, fd := range sec.Fields {
			if indexReadFailed(fd.Help) {
				return true
			}
		}
	}
	return false
}

// indexReadFailed reports whether s is the market's own note that it could
// not read the index as too new for it.
func indexReadFailed(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "schemaversion") || strings.Contains(s, "索引签名不可信") || strings.Contains(l, "unsupported index")
}

// withoutIndexError is sec with the market's raw index error cleared, since
// the friendly notice stands in its place.
func withoutIndexError(sec settingsSection) settingsSection {
	if indexReadFailed(sec.Description) {
		sec.Description = ""
	}
	if len(sec.Fields) == 0 {
		return sec
	}
	fields := make([]settingsField, len(sec.Fields))
	copy(fields, sec.Fields)
	for i := range fields {
		if indexReadFailed(fields[i].Help) {
			fields[i].Help = ""
		}
	}
	sec.Fields = fields
	return sec
}
