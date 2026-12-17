package shell

import "github.com/ebitengine/purego/objc"

// optionKeysDown reads which Option keys are down from the event AppKit is
// handling: the low bits of its flags tell the sides apart (IOLLEvent.h's
// NX_DEVICELALTKEYMASK and NX_DEVICERALTKEYMASK). Main thread only.
func optionKeysDown() (left, right bool) {
	class := objc.GetClass("NSApplication")
	if class == 0 {
		return false, false
	}
	app := objc.ID(class).Send(objc.RegisterName("sharedApplication"))
	event := app.Send(objc.RegisterName("currentEvent"))
	if event == 0 {
		return false, false
	}
	return optionSides(uint(event.Send(objc.RegisterName("modifierFlags"))))
}

func optionSides(flags uint) (left, right bool) {
	const leftOption, rightOption = 0x20, 0x40
	return flags&leftOption != 0, flags&rightOption != 0
}
