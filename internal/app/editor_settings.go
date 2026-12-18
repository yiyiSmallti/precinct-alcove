package app

import (
	"runtime"
	"time"
)

const (
	// DefaultEditorAutoSaveDelayMs is the pause after the last edit before
	// auto-save writes to disk.
	DefaultEditorAutoSaveDelayMs = 1000
	MinEditorAutoSaveDelayMs     = 250
	MaxEditorAutoSaveDelayMs     = 10000
)

// EditorSettings holds user preferences for the built-in file editor.
// Zero values mean defaults, so existing settings.json files stay compatible.
type EditorSettings struct {
	AutoSave           bool   `json:"autoSave,omitempty"`
	AutoSaveDelayMs    int    `json:"autoSaveDelayMs,omitempty"`
	FormatOnSave       bool   `json:"formatOnSave,omitempty"`
	FormatCommand      string `json:"formatCommand,omitempty"`
	TabSize            int    `json:"tabSize,omitempty"`
	IndentStyle        string `json:"indentStyle,omitempty"`        // "", "auto", "spaces", "tabs"
	WordWrap           string `json:"wordWrap,omitempty"`           // "", "on", "off"
	EndOfLine          string `json:"endOfLine,omitempty"`          // "", "auto", "lf", "crlf"
	InsertFinalNewline bool   `json:"insertFinalNewline,omitempty"` // add trailing newline on save
	FontSize           int    `json:"fontSize,omitempty"`           // 0 means default (13)
	MarkdownSplit      bool   `json:"markdownSplit,omitempty"`      // open Markdown editing with side-by-side preview
	MarkdownLive       bool   `json:"markdownLive,omitempty"`       // open Markdown editing what you see is what you get
	NoLanguageServers  bool   `json:"noLanguageServers,omitempty"`  // look code up by name only
	Minimap            bool   `json:"minimap,omitempty"`            // the whole file small beside the text
	SpellCheck         bool   `json:"spellCheck,omitempty"`         // in Markdown being edited and the chat box
	LinkPreviews       bool   `json:"linkPreviews,omitempty"`       // resting on a link asks its page what it is
}

// EffectiveAutoSaveDelay returns the clamped auto-save delay.
func (e EditorSettings) EffectiveAutoSaveDelay() time.Duration {
	ms := e.AutoSaveDelayMs
	if ms == 0 {
		ms = DefaultEditorAutoSaveDelayMs
	}
	if ms < MinEditorAutoSaveDelayMs {
		ms = MinEditorAutoSaveDelayMs
	}
	if ms > MaxEditorAutoSaveDelayMs {
		ms = MaxEditorAutoSaveDelayMs
	}
	return time.Duration(ms) * time.Millisecond
}

// EffectiveWordWrap reports whether soft line wrap is enabled (on by default).
func (e EditorSettings) EffectiveWordWrap() bool {
	return e.WordWrap != "off"
}

// EffectiveIndentStyle normalizes IndentStyle to "auto", "spaces", or "tabs".
func (e EditorSettings) EffectiveIndentStyle() string {
	switch e.IndentStyle {
	case "spaces", "tabs":
		return e.IndentStyle
	default:
		return "auto"
	}
}

// EffectiveTabSize returns 0 (language default) or a clamped tab width.
func (e EditorSettings) EffectiveTabSize() int {
	switch e.TabSize {
	case 2, 4, 8:
		return e.TabSize
	default:
		return 0
	}
}

// EffectiveEndOfLine normalizes EndOfLine to "auto", "lf", or "crlf".
func (e EditorSettings) EffectiveEndOfLine() string {
	switch e.EndOfLine {
	case "lf", "crlf":
		return e.EndOfLine
	default:
		return "auto"
	}
}

// DefaultNewFileLineEnding returns "\r\n" or "\n" for files with no line breaks yet.
func (e EditorSettings) DefaultNewFileLineEnding() string {
	switch e.EffectiveEndOfLine() {
	case "crlf":
		return "\r\n"
	case "lf":
		return "\n"
	default:
		if runtime.GOOS == "windows" {
			return "\r\n"
		}
		return "\n"
	}
}

// EffectiveFontSize returns the configured editor font size in DIPs (default 13).
func (e EditorSettings) EffectiveFontSize() float32 {
	if e.FontSize < 10 || e.FontSize > 24 {
		return 13
	}
	return float32(e.FontSize)
}
