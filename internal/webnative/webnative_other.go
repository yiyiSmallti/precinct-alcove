//go:build !darwin && !windows

package webnative

import (
	"context"

	"github.com/egoist/mygo"
)

const engineKeepsBodies = false

func sendMouse(context.Context, *mygo.WebView, []Mouse) error  { return ErrUnsupported }
func sendKey(context.Context, *mygo.WebView, Key) error        { return ErrUnsupported }
func insertText(context.Context, *mygo.WebView, string) error  { return ErrUnsupported }
func endInput(*mygo.WebView)                                   {}
func onDialog(*mygo.WebView, func(*Dialog) bool, func()) error { return ErrUnsupported }
func watchDownloads(*mygo.WebView, func(string, error)) error  { return ErrUnsupported }
func starting(*mygo.WebView, string) Transfer                  { return nil }
func onlyPaused(*mygo.WebView, string, error) bool             { return false }
func forget(*mygo.WebView)                                     {}
func recordNetwork(*mygo.WebView) error                        { return ErrUnsupported }
func stopNetwork(*mygo.WebView)                                {}
func logOf(*mygo.WebView) *requestLog                          { return nil }
func responseBody(context.Context, *mygo.WebView, Request) (Body, error) {
	return Body{}, ErrUnsupported
}
