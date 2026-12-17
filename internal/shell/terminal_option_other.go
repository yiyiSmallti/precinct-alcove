//go:build !darwin

package shell

func optionKeysDown() (left, right bool) { return false, false }
