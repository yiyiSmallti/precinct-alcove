package theme

import "strings"

// builtinSpec is a compact description of a built-in theme. completeColors
// expands the remaining neutrals from these core colors so every theme has
// its own paper, ground, ink, accent and state pigments without repeating
// two dozen derived values.
type builtinSpec struct {
	id, name    string
	light, dark Colors
	lightTokens TokenColors
	darkTokens  TokenColors
	fixedEditor bool
	fixedLight  CodeColors
	fixedDark   CodeColors
}

func paletteColors(paper, ground, ink, accent, done, waiting, danger, term, termInk, stopped string) Colors {
	return Colors{
		Ground: ground, Paper: paper, Ink: ink, Accent: accent,
		Done: done, Waiting: waiting, Danger: danger,
		Term: term, TermInk: termInk, Stopped: stopped,
	}
}

var builtinSpecs = []builtinSpec{
	{
		id: "shiqing", name: "石青",
		light: paletteColors("#FCFDFD", "#ECEFEF", "#172027", "#1D5C99", "#1E7A52", "#9A5B00", "#C2361F", "#F5F7F7", "#243039", "#66707A"),
		dark:  paletteColors("#161B1F", "#0E1215", "#E3E9EC", "#7AAEE4", "#5CC08E", "#F0A242", "#F27C63", "#1B2227", "#D5DEE2", "#98A2AA"),
		// The default editor colors follow MyGo's GitHub light palette.
		lightTokens: TokenColors{
			Keyword: "#cf222e", Type: "#953800", Function: "#8250df", Variable: "#172027",
			Property: "#0550ae", Constant: "#0550ae", Number: "#0550ae", String: "#0a3069",
			Escape: "#0550ae", Regexp: "#116329", Comment: "#6e7781", Operator: "#cf222e",
			Punctuation: "#172027", Tag: "#116329", Attribute: "#0550ae", Meta: "#8250df",
			Heading: "#0550ae", Emphasis: "#172027", Strong: "#172027", Link: "#0a3069",
			Code: "#0a3069", Inserted: "#116329", Deleted: "#82071e", Invalid: "#d1242f",
		},
		// And MyGo's GitHub dark palette in the dark.
		darkTokens: TokenColors{
			Keyword: "#ff7b72", Type: "#ffa657", Function: "#d2a8ff", Variable: "#e3e9ec",
			Property: "#79c0ff", Constant: "#79c0ff", Number: "#79c0ff", String: "#a5d6ff",
			Escape: "#79c0ff", Regexp: "#7ee787", Comment: "#8b949e", Operator: "#ff7b72",
			Punctuation: "#e3e9ec", Tag: "#7ee787", Attribute: "#79c0ff", Meta: "#d2a8ff",
			Heading: "#79c0ff", Emphasis: "#e3e9ec", Strong: "#e3e9ec", Link: "#a5d6ff",
			Code: "#a5d6ff", Inserted: "#7ee787", Deleted: "#ffa198", Invalid: "#f85149",
		},
	},
	{
		id: "xuanzhi", name: "宣纸",
		light: paletteColors("#FBF7EE", "#F1EBDD", "#2B2118", "#9A3B17", "#2F6B3A", "#8A5300", "#A12B22", "#F5EFE3", "#2B2118", "#756A5E"),
		dark:  paletteColors("#1D1711", "#140F0A", "#EFE6D9", "#E7A36D", "#85C995", "#E9C26B", "#F18C7A", "#17130E", "#E6DDD0", "#A2988C"),
		lightTokens: TokenColors{
			Keyword: "#9A3B17", Type: "#8A5300", Function: "#6E3B78", String: "#2F6B3A",
			Number: "#8A5300", Comment: "#756A5E", Tag: "#A12B22", Heading: "#9A3B17",
		},
		darkTokens: TokenColors{
			Keyword: "#E7A36D", Type: "#E9C26B", Function: "#D3A6E6", String: "#85C995",
			Number: "#E9C26B", Comment: "#A2988C", Tag: "#F18C7A", Heading: "#E7A36D",
		},
	},
	{
		id: "songyan", name: "松烟",
		light: paletteColors("#F7F8F7", "#E9ECEA", "#19211E", "#315D50", "#28653F", "#7E5700", "#A63229", "#EFF2F0", "#1D2923", "#68726D"),
		dark:  paletteColors("#161C1A", "#0E1211", "#E2E9E6", "#8FC8B5", "#84C79B", "#E5BD6E", "#F08A7B", "#111715", "#DCE4E1", "#97A29E"),
		lightTokens: TokenColors{
			Keyword: "#315D50", Type: "#7E5700", Function: "#3D6275", String: "#28653F",
			Number: "#7E5700", Comment: "#68726D", Tag: "#A63229", Heading: "#315D50",
		},
		darkTokens: TokenColors{
			Keyword: "#8FC8B5", Type: "#E5BD6E", Function: "#9CC6DA", String: "#84C79B",
			Number: "#E5BD6E", Comment: "#97A29E", Tag: "#F08A7B", Heading: "#8FC8B5",
		},
	},
	{
		id: "daiyu", name: "黛紫",
		light: paletteColors("#FAF7FD", "#ECE7F2", "#241C2C", "#5A3F8E", "#356744", "#805700", "#A32A47", "#F2ECF9", "#281E34", "#726980"),
		dark:  paletteColors("#1A141F", "#110D16", "#EDE5F2", "#C8AAF0", "#8BC99C", "#E7C06F", "#F18B9F", "#15101A", "#E7DFED", "#A198AA"),
		lightTokens: TokenColors{
			Keyword: "#5A3F8E", Type: "#805700", Function: "#2E5D86", String: "#356744",
			Number: "#805700", Comment: "#726980", Tag: "#A32A47", Heading: "#5A3F8E",
		},
		darkTokens: TokenColors{
			Keyword: "#C8AAF0", Type: "#E7C06F", Function: "#91C2EE", String: "#8BC99C",
			Number: "#E7C06F", Comment: "#A198AA", Tag: "#F18B9F", Heading: "#C8AAF0",
		},
	},
	{
		id: "qingci", name: "青瓷",
		light: paletteColors("#F7FBFA", "#E8F0EE", "#182623", "#216B5E", "#28684C", "#805B00", "#A53A2F", "#EDF5F3", "#1D2E2A", "#657773"),
		dark:  paletteColors("#131C1A", "#0B1211", "#E0ECE8", "#86D0C0", "#84C99C", "#E5C06D", "#EF8A7B", "#0F1716", "#DAE7E3", "#96A6A2"),
		lightTokens: TokenColors{
			Keyword: "#216B5E", Type: "#805B00", Function: "#346985", String: "#28684C",
			Number: "#805B00", Comment: "#657773", Tag: "#A53A2F", Heading: "#216B5E",
		},
		darkTokens: TokenColors{
			Keyword: "#86D0C0", Type: "#E5C06D", Function: "#94CBE6", String: "#84C99C",
			Number: "#E5C06D", Comment: "#96A6A2", Tag: "#EF8A7B", Heading: "#86D0C0",
		},
	},
	{
		id: "haiyan", name: "海盐",
		light: paletteColors("#F7FBFD", "#E7EFF4", "#17242C", "#195E87", "#28664A", "#805800", "#A63228", "#ECF4F8", "#1A2B35", "#647580"),
		dark:  paletteColors("#131B22", "#0B1015", "#E1EAF0", "#84C5EA", "#82C99D", "#E5BE6D", "#F08A7C", "#0F161B", "#DBE5EC", "#94A3AE"),
		lightTokens: TokenColors{
			Keyword: "#195E87", Type: "#805800", Function: "#4A5D9A", String: "#28664A",
			Number: "#805800", Comment: "#647580", Tag: "#A63228", Heading: "#195E87",
		},
		darkTokens: TokenColors{
			Keyword: "#84C5EA", Type: "#E5BE6D", Function: "#A7B8EE", String: "#82C99D",
			Number: "#E5BE6D", Comment: "#94A3AE", Tag: "#F08A7C", Heading: "#84C5EA",
		},
	},
	{
		id: "hupo", name: "琥珀",
		light: paletteColors("#FDF9F0", "#F2E9D9", "#2A2114", "#8A4B12", "#3B6633", "#7D5300", "#A33420", "#F8F0E0", "#2D2418", "#776A57"),
		dark:  paletteColors("#1D160D", "#141008", "#F0E8D8", "#E8B46E", "#8BC795", "#EBC26B", "#F08B73", "#17120B", "#E8DFCF", "#A39886"),
		lightTokens: TokenColors{
			Keyword: "#8A4B12", Type: "#7D5300", Function: "#6E4D75", String: "#3B6633",
			Number: "#7D5300", Comment: "#776A57", Tag: "#A33420", Heading: "#8A4B12",
		},
		darkTokens: TokenColors{
			Keyword: "#E8B46E", Type: "#EBC26B", Function: "#D5AEDB", String: "#8BC795",
			Number: "#EBC26B", Comment: "#A39886", Tag: "#F08B73", Heading: "#E8B46E",
		},
	},
	{
		id: "taiyuan", name: "苔原",
		light: paletteColors("#F8FAF4", "#EBEFE1", "#1F281B", "#4C6B2B", "#30643A", "#7C5600", "#A03428", "#F0F4E8", "#232D1E", "#6C7462"),
		dark:  paletteColors("#161B12", "#0E120B", "#E6EBDD", "#B1D48A", "#88C995", "#E6BD6B", "#EF8A76", "#11160F", "#DEE5D5", "#9CA394"),
		lightTokens: TokenColors{
			Keyword: "#4C6B2B", Type: "#7C5600", Function: "#466A64", String: "#30643A",
			Number: "#7C5600", Comment: "#6C7462", Tag: "#A03428", Heading: "#4C6B2B",
		},
		darkTokens: TokenColors{
			Keyword: "#B1D48A", Type: "#E6BD6B", Function: "#A6D0C8", String: "#88C995",
			Number: "#E6BD6B", Comment: "#9CA394", Tag: "#EF8A76", Heading: "#B1D48A",
		},
	},
	{
		id: "sakura", name: "樱花",
		light: paletteColors("#FDF7F9", "#F3E7EC", "#2C1E25", "#9B375F", "#3A684C", "#815500", "#A82B40", "#F8EDF2", "#301F28", "#7B6972"),
		dark:  paletteColors("#1E151A", "#150E12", "#F0E3E9", "#EDA3BE", "#89C99B", "#E8BF70", "#F28B9D", "#181116", "#E8DBE1", "#A5979D"),
		lightTokens: TokenColors{
			Keyword: "#9B375F", Type: "#815500", Function: "#6B4A85", String: "#3A684C",
			Number: "#815500", Comment: "#7B6972", Tag: "#A82B40", Heading: "#9B375F",
		},
		darkTokens: TokenColors{
			Keyword: "#EDA3BE", Type: "#E8BF70", Function: "#D3A9E6", String: "#89C99B",
			Number: "#E8BF70", Comment: "#A5979D", Tag: "#F28B9D", Heading: "#EDA3BE",
		},
	},
	{
		id: "jiye", name: "极夜",
		light: paletteColors("#F7F9FD", "#E7ECF5", "#182035", "#2D5A9E", "#2B644C", "#7E5600", "#A32E38", "#EEF2FA", "#1C2740", "#657086"),
		dark:  paletteColors("#101622", "#090D16", "#E0E7F3", "#8CB7EE", "#84C69F", "#E6BF72", "#F18B8B", "#0C111B", "#D9E2F0", "#929DB2"),
		lightTokens: TokenColors{
			Keyword: "#2D5A9E", Type: "#7E5600", Function: "#5C4C99", String: "#2B644C",
			Number: "#7E5600", Comment: "#657086", Tag: "#A32E38", Heading: "#2D5A9E",
		},
		darkTokens: TokenColors{
			Keyword: "#8CB7EE", Type: "#E6BF72", Function: "#B3A7F0", String: "#84C69F",
			Number: "#E6BF72", Comment: "#929DB2", Tag: "#F18B8B", Heading: "#8CB7EE",
		},
	},
	{
		id: "moyu", name: "墨玉",
		light: paletteColors("#F8FAF9", "#E9EEEC", "#1B2522", "#2A6C62", "#2B6845", "#7E5700", "#A3302A", "#EEF4F2", "#1F2C28", "#65736F"),
		dark:  paletteColors("#121B18", "#0A110F", "#E0EAE6", "#8AD0C2", "#84C89A", "#E5BF6E", "#EF8B7D", "#0E1614", "#DAE6E2", "#95A39F"),
		lightTokens: TokenColors{
			Keyword: "#2A6C62", Type: "#7E5700", Function: "#3D5F7A", String: "#2B6845",
			Number: "#7E5700", Comment: "#65736F", Tag: "#A3302A", Heading: "#2A6C62",
		},
		darkTokens: TokenColors{
			Keyword: "#8AD0C2", Type: "#E5BF6E", Function: "#9BC4E1", String: "#84C89A",
			Number: "#E5BF6E", Comment: "#95A39F", Tag: "#EF8B7D", Heading: "#8AD0C2",
		},
	},
	{
		id: "mushan", name: "暮山",
		light: paletteColors("#FBF7F5", "#EFE7E3", "#2A2220", "#8E4632", "#346548", "#7F5600", "#A32D27", "#F5EDEA", "#2E2422", "#786A66"),
		dark:  paletteColors("#1C1512", "#130E0C", "#EFE4DF", "#E7A07F", "#87C795", "#E7BD6D", "#F08A79", "#17110F", "#E7DCD7", "#A39791"),
		lightTokens: TokenColors{
			Keyword: "#8E4632", Type: "#7F5600", Function: "#6D4E7A", String: "#346548",
			Number: "#7F5600", Comment: "#786A66", Tag: "#A32D27", Heading: "#8E4632",
		},
		darkTokens: TokenColors{
			Keyword: "#E7A07F", Type: "#E7BD6D", Function: "#D3AFE3", String: "#87C795",
			Number: "#E7BD6D", Comment: "#A39791", Tag: "#F08A79", Heading: "#E7A07F",
		},
	},
}

var builtins = buildBuiltins()

func buildBuiltins() []ThemeDef {
	out := make([]ThemeDef, 0, len(builtinSpecs))
	for i, spec := range builtinSpecs {
		var fallbackLight, fallbackDark Colors
		if i > 0 {
			fallbackLight, fallbackDark = defaultDef.Light, defaultDef.Dark
		}
		light := completeColors(spec.light, false, fallbackLight)
		dark := completeColors(spec.dark, true, fallbackDark)
		def := ThemeDef{
			Version: Version, ID: spec.id, Name: spec.name, Base: "light",
			Light: light, Dark: dark,
			EditorLight: derivedCodeColors(light, false, spec.lightTokens),
			EditorDark:  derivedCodeColors(dark, true, spec.darkTokens),
		}
		if spec.fixedEditor {
			def.EditorLight, def.EditorDark = spec.fixedLight, spec.fixedDark
		}
		if i == 0 {
			defaultDef = def
		}
		out = append(out, def)
	}
	return out
}

// defaultDef is initialized while builtins are built; Default returns it.
var defaultDef ThemeDef

// Default returns the 石青 theme, Alcove's standard look.
func Default() ThemeDef { return defaultDef }

// Builtins returns a copy of the built-in theme library.
func Builtins() []ThemeDef {
	out := make([]ThemeDef, len(builtins))
	for i, def := range builtins {
		out[i] = def.Clone()
	}
	return out
}

// Find looks for a theme id in the built-in library and then in custom.
func Find(id string, custom []ThemeDef) (ThemeDef, bool) {
	if strings.TrimSpace(id) == "" {
		return ThemeDef{}, false
	}
	id = NormalizeID(id)
	for _, def := range builtins {
		if def.ID == id {
			return def.Clone(), true
		}
	}
	for _, def := range custom {
		if NormalizeID(def.ID) == id {
			return def.Clone(), true
		}
	}
	return ThemeDef{}, false
}

// UniqueID returns an id that does not collide with a built-in or existing
// custom theme.
func UniqueID(id string, custom []ThemeDef) string {
	base := NormalizeID(id)
	if _, found := Find(base, custom); !found {
		return base
	}
	for n := 2; ; n++ {
		candidate := base + "-" + itoa(n)
		if _, found := Find(candidate, custom); !found {
			return candidate
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
