//go:build !windows && !darwin

package i18n

func nativeLanguage() string { return "" }
