//go:build !darwin && !linux

package taskbrowser

import "os"

func openRegular(*os.Root, string) (*os.File, error) { return nil, os.ErrPermission }
