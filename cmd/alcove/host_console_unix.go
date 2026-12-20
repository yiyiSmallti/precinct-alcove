//go:build !windows

package main

// attachConsole is for Windows, where the app is not a console program.
func attachConsole() {}
