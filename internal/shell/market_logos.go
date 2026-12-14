package shell

import (
	"embed"
	"hash/fnv"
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

// pluginIconSpec is a first-party plugin's own SVG mark and accent color.
type pluginIconSpec struct {
	svg *ui.SVG
	col ui.Color
}

// First-party plugin marks adapted from the Precinct design system
// (site/src/components/Sprite.astro) on a 24x24 grid, plus dedicated marks
// for runtime plugins.
var (
	icMarkIndex    = icon(`<circle cx="12" cy="12" r="5" fill="currentColor" fill-opacity=".15" stroke="none"/><circle cx="12" cy="12" r="3.2" fill="currentColor" stroke="none"/><path d="M4.98 13.62A7.2 7.2 0 0 1 15.92 5.96M19.02 10.38A7.2 7.2 0 0 1 8.08 18.04" stroke-width="1.2"/><circle cx="15.92" cy="5.96" r="1.45" fill="currentColor" stroke="none"/><circle cx="8.08" cy="18.04" r="1.45" fill="currentColor" stroke="none"/>`)
	icMarkCloister = icon(`<path d="M4 20v-7a2.67 2.67 0 0 1 5.33 0v7zM9.33 20v-7a2.67 2.67 0 0 1 5.34 0v7zM14.67 20v-7A2.67 2.67 0 0 1 20 13v7z" fill="currentColor" fill-opacity=".15" stroke="none"/><path d="M2.5 5.5h19M4 20v-7a2.67 2.67 0 0 1 5.33 0v7M9.33 20v-7a2.67 2.67 0 0 1 5.34 0v7M14.67 20v-7A2.67 2.67 0 0 1 20 13v7M2.5 20h19" stroke-width="1.5"/><circle cx="12" cy="12.8" r="1.1" fill="currentColor" stroke="none"/>`)
	icMarkDovetail = icon(`<path d="M10 5h8a3 3 0 0 1 3 3v8a3 3 0 0 1-3 3h-8v-4l4.5 1.5v-9L10 9z" fill="currentColor" fill-opacity=".15" stroke="none"/><rect x="3" y="5" width="18" height="14" rx="3" stroke-width="1.5"/><path d="M10 5v4l4.5-1.5v9L10 15v4" stroke-width="1.5"/><circle cx="17.7" cy="12" r="1.15" fill="currentColor" stroke="none"/>`)
	icMarkQuire    = icon(`<path d="M12 6.5C9.5 4.7 6.6 4.2 3 4.6v13.2c3.6-.4 6.5.1 9 1.9z" fill="currentColor" fill-opacity=".15" stroke="none"/><path d="M12 6.5C9.5 4.7 6.6 4.2 3 4.6v13.2c3.6-.4 6.5.1 9 1.9 2.5-1.8 5.4-2.3 9-1.9V4.6c-3.6-.4-6.5.1-9 1.9zM12 6.5v13.2" stroke-width="1.5"/><path d="M6.3 4.5h2.2v5.4l-1.1-.95-1.1.95z" fill="currentColor" stroke="none"/>`)
	icMarkMuniment = icon(`<path d="M4 11a8 5.5 0 0 1 16 0v1H4z" fill="currentColor" fill-opacity=".15" stroke="none"/><path d="M4 11a8 5.5 0 0 1 16 0v8.5H4z" stroke-width="1.5"/><path d="M4 12h16" stroke-width="1.1"/><path d="M10.5 12.6h3v3.3a1.5 1.5 0 0 1-3 0z" fill="currentColor" stroke="none"/>`)
	icMarkPstack   = icon(`<rect x="3" y="16.4" width="18" height="4.2" rx="2.1" fill="currentColor" fill-opacity=".15" stroke-width="1.5"/><rect x="5.5" y="9.8" width="13" height="4" rx="2" fill="currentColor" fill-opacity=".15" stroke-width="1.5"/><rect x="8" y="3.8" width="8" height="3.8" rx="1.9" fill="currentColor" stroke="none"/>`)
	icMarkCLI      = icon(`<path d="M3 8.3V7.5a3 3 0 0 1 3-3h12a3 3 0 0 1 3 3v.8z" fill="currentColor" fill-opacity=".15" stroke="none"/><rect x="3" y="4.5" width="18" height="15" rx="3" stroke-width="1.5"/><path d="M3 8.3h18" stroke-width="1"/><path d="M7 11.4l2.6 2.4L7 16.2" stroke-width="1.6"/><rect x="11.6" y="15.2" width="5" height="1.7" rx=".85" fill="currentColor" stroke="none"/>`)
	icMarkRuntimes = icon(`<circle cx="12" cy="12" r="4.4" fill="currentColor" fill-opacity=".15" stroke-width="1"/><circle cx="12" cy="12" r="7.6" stroke-width="1.5"/><circle cx="12" cy="12" r="1.9" fill="currentColor" stroke="none"/><circle cx="17.37" cy="6.63" r="2" fill="currentColor" stroke="none"/><circle cx="8.89" cy="15.11" r="1.2" fill="currentColor" stroke="none"/>`)
	icMarkBrowser  = icon(`<rect x="2.5" y="4" width="19" height="16" rx="3.2" stroke-width="1.8"/><path d="M3 8.8h18" stroke-width="1.5"/><circle cx="5.6" cy="6.5" r=".85" fill="currentColor" stroke="none"/><circle cx="8.5" cy="6.5" r=".85" fill="currentColor" stroke="none"/><path d="m15.7 11.1-2.1 5-5.3 1.8 2.1-5.1z" fill="currentColor" stroke="none"/><circle cx="12" cy="14.5" r=".85" stroke="none" fill="white"/>`)
	icMarkComputer = icon(`<path d="M11.7 16.5H5a2.5 2.5 0 0 1-2.5-2.5V6A2.5 2.5 0 0 1 5 3.5h14A2.5 2.5 0 0 1 21.5 6v5.4M10 16.5l-.9 4M6.6 20.5h6.1" stroke-width="1.8"/><path d="m13.2 10.2 8.7 4.1-3.7 1.2 2.9 3.5-1.8 1.5-2.9-3.6-1.8 3.3z" fill="currentColor" stroke-width=".8"/>`)
	icMarkPi       = icon(`<path d="M4.5 7.5h15" stroke-width="2"/><path d="M9 7.5v9.5c0 1.1-.6 1.8-1.5 2" stroke-width="2"/><path d="M15 7.5v8.2c0 1.8.9 2.8 2.4 2.8.8 0 1.4-.3 1.9-.9" stroke-width="2"/>`)
	icMarkBridge   = icon(`<path d="M4 16v-3a8 8 0 0 1 16 0v3" stroke-width="1.6"/><path d="M3 16h18" stroke-width="1.6"/><path d="M8 16v-5.5M12 16V8M16 16v-5.5" stroke-width="1.2"/>`)
)

// design-value: fixed per-plugin brand icon accent colors
var pluginBrandIcons = map[string]pluginIconSpec{
	"@precinct/browser":       {icMarkBrowser, ui.Hex("#087F79")},  // design-value: plugin brand accent
	"@precinct/computer-use":  {icMarkComputer, ui.Hex("#6051CC")}, // design-value: plugin brand accent
	"@precinct/daily":         {icMarkIndex, ui.Hex("#1F6E7A")},    // design-value: plugin brand accent
	"@precinct/cloister":      {icMarkCloister, ui.Hex("#3B5B8C")}, // design-value: plugin brand accent
	"@precinct/dovetail":      {icMarkDovetail, ui.Hex("#2A7B88")}, // design-value: plugin brand accent
	"@precinct/quire":         {icMarkQuire, ui.Hex("#B4691E")},    // design-value: plugin brand accent
	"@precinct/muniment":      {icMarkMuniment, ui.Hex("#6E4B8E")}, // design-value: plugin brand accent
	"@precinct/pstack":        {icMarkPstack, ui.Hex("#2E7D5B")},   // design-value: plugin brand accent
	"@precinct/pi":            {icMarkPi, ui.Hex("#4F46E5")},       // design-value: plugin brand accent
	"@precinct/dsh":           {icMarkRuntimes, ui.Hex("#475569")}, // design-value: plugin brand accent
	"@precinct/alcove-bridge": {icMarkBridge, ui.Hex("#2563EB")},   // design-value: plugin brand accent
}

// design-value: deterministic brand palette for third-party plugin icons
var pluginFallbackPalette = []ui.Color{
	ui.Hex("#2A7B88"), // design-value: plugin brand accent
	ui.Hex("#3B5B8C"), // design-value: plugin brand accent
	ui.Hex("#2E7D5B"), // design-value: plugin brand accent
	ui.Hex("#B4691E"), // design-value: plugin brand accent
	ui.Hex("#6E4B8E"), // design-value: plugin brand accent
	ui.Hex("#A3475C"), // design-value: plugin brand accent
	ui.Hex("#4F46E5"), // design-value: plugin brand accent
	ui.Hex("#475569"), // design-value: plugin brand accent
}

func pluginColor(name string) ui.Color {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return pluginFallbackPalette[int(h.Sum32())%len(pluginFallbackPalette)]
}

// pluginAgentLogoID maps a runtime plugin package name to an agent logo id
// when one exists (e.g. @precinct/claude-code -> claude, @precinct/codex -> codex).
func pluginAgentLogoID(name string) string {
	short := displayName(name)
	if short == "claude-code" {
		short = "claude"
	}
	if agentLogos[short] != nil {
		return short
	}
	return ""
}

// marketCardPackage extracts the package name from a dovetail market card's
// caption (first line), or "" for any other plugin's card.
func marketCardPackage(plugin, page, caption string) string {
	if plugin != "@precinct/dovetail" || page != "market" {
		return ""
	}
	name, _, _ := strings.Cut(caption, "\n")
	return strings.TrimSpace(name)
}

// Dovetail puts the package name on the first caption line for every card,
// including installed packages whose cards have no install action.
func marketCardLogo(plugin, page, caption string) *ui.Bitmap {
	name := marketCardPackage(plugin, page, caption)
	if name == "" {
		return nil
	}
	return marketLogos[name]
}

func pluginLogoTile(c *ui.Context, logo *ui.Bitmap, size float32) {
	// On the light sheet the logo's ground is the paper's white; in the dark
	// a white tile reads as a sticker on the page, so it takes the surface's
	// own wash as the agent marks do.
	ground := white
	if c.Theme().Dark {
		ground = c.Theme().Text.Alpha(0.1)
	}
	ui.Row(c).Size(size, size).Shrink(0).Radius(size/4).
		Background(ground).Border(1, c.Theme().Border).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Image(c, logo).Fit(ui.Contain).Size(size*0.75, size*0.75)
	})
}

// tintedIconTile draws an SVG mark on a softly tinted rounded square.
func tintedIconTile(c *ui.Context, ic *ui.SVG, col ui.Color, size float32) {
	ui.Column(c).Size(size, size).Shrink(0).Radius(size / 4).
		Background(col.Alpha(0.13)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Icon(c, ic).Size(size*0.58, size*0.58).TextColor(col)
	})
}

// pluginMonogramTile draws a plugin's initial on a deterministic tinted square
// so even third-party plugins without custom art are easy to tell apart.
func pluginMonogramTile(c *ui.Context, name string, size float32) {
	col := pluginColor(name)
	letter := strings.ToUpper(initial(displayName(name)))
	ui.Column(c).Size(size, size).Shrink(0).Radius(size / 4).
		Background(col.Alpha(0.14)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, letter).FontSize(size * 0.46).FontWeight(700).TextColor(col).SingleLine()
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
