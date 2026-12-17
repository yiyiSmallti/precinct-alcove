package app

// DiffOptions are the user's choices for the editor extras. Zero values are
// the defaults. The diff viewer's own options are in diff-view.json.
type DiffOptions struct {
	// LineHeight is the editor's line height in percent of the font size; 0 is 150.
	LineHeight int `json:"lineHeight,omitempty"`
	// FontWeight is the editor's font weight; 0 is the font's regular one.
	FontWeight int `json:"fontWeight,omitempty"`
	// NoLigatures draws "=>" and the like as separate characters.
	NoLigatures bool `json:"noLigatures,omitempty"`
	// InlineBlame opens code files with each line's author beside it.
	InlineBlame bool `json:"inlineBlame,omitempty"`
	// MarkdownSource opens Markdown files on their source.
	MarkdownSource bool `json:"markdownSource,omitempty"`
	// PreviewTabs has the files clicked in the tree share one tab until kept.
	PreviewTabs bool `json:"previewTabs,omitempty"`
}

// EffectiveLineHeight is the line height as a multiple of the font size, 0
// for the editor's own.
func (o DiffOptions) EffectiveLineHeight() float32 {
	if o.LineHeight < 100 || o.LineHeight > 300 {
		return 0
	}
	return float32(o.LineHeight) / 100
}

// EffectiveFontWeight is the font weight, 0 for the font's regular one.
func (o DiffOptions) EffectiveFontWeight() int {
	if o.FontWeight < 100 || o.FontWeight > 900 {
		return 0
	}
	return o.FontWeight
}

// FontFeatures are the OpenType features the editor's font is drawn with.
func (o DiffOptions) FontFeatures() string {
	if o.NoLigatures {
		return "liga=0,clig=0,calt=0"
	}
	return ""
}
