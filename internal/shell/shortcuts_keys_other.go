//go:build !darwin && !windows

package shell

func watchModifierTaps(func(tapEvent)) func() { return nil }

func systemTakenKeys([]chord) []chord { return nil }
