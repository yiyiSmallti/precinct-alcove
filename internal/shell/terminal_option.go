package shell

import "github.com/egoist/mygo/ui"

// MyGo makes both Option keys Alt, or neither, and its key events do not say
// which is down. One side alone is done here: that side's keys go to the
// program as Alt's (the character after Esc), the other side types what the
// layout has for it.

// optionSideKeys is the vterm.Options.OnKey that makes the Option key of side
// Alt; down tells which Option keys are down during the key event.
func optionSideKeys(side string, down func() (left, right bool), send func([]byte)) func(ui.Modifiers, ui.Key) bool {
	return func(mods ui.Modifiers, key ui.Key) bool {
		if mods&ui.Alt == 0 || mods&ui.Super != 0 {
			return false
		}
		text := keyText(mods, key)
		if text == "" {
			return false // arrows and the like carry Alt on their own
		}
		left, right := down()
		if side == "left" && !left || side == "right" && !right {
			return false
		}
		send([]byte("\x1b" + text))
		return true
	}
}

var shiftedKeys = map[ui.Key]string{
	ui.Key1: "!", ui.Key2: "@", ui.Key3: "#", ui.Key4: "$", ui.Key5: "%", ui.Key6: "^", ui.Key7: "&", ui.Key8: "*", ui.Key9: "(", ui.Key0: ")",
	ui.KeyMinus: "_", ui.KeyEqual: "+", ui.KeyComma: "<", ui.KeyPeriod: ">", ui.KeySlash: "?", ui.KeySemicolon: ":", ui.KeyQuote: "\"",
	ui.KeyBracketLeft: "{", ui.KeyBracketRight: "}", ui.KeyBackslash: "|", ui.KeyBackquote: "~",
}

var plainKeys = map[ui.Key]string{
	ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'",
	ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`", ui.KeySpace: " ",
	ui.KeyBackspace: "\x7f", ui.KeyEnter: "\r", ui.KeyEscape: "\x1b", ui.KeyTab: "\t",
}

// keyText is what key sends without Option, "" for a key that sends a
// sequence of its own.
func keyText(mods ui.Modifiers, key ui.Key) string {
	letter := rune(0)
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		letter = 'a' + rune(key-ui.KeyA)
	case key >= ui.Key0 && key <= ui.Key9 && mods&ui.Shift == 0:
		return string('0' + rune(key-ui.Key0))
	}
	switch {
	case letter != 0 && mods&ui.Ctrl != 0:
		return string(letter - 'a' + 1)
	case letter != 0 && mods&ui.Shift != 0:
		return string(letter - 'a' + 'A')
	case letter != 0:
		return string(letter)
	}
	if mods&ui.Shift != 0 {
		if key == ui.KeyTab {
			return ""
		}
		if s := shiftedKeys[key]; s != "" {
			return s
		}
	}
	return plainKeys[key]
}
