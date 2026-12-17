//go:build !darwin && !windows

package cookieimport

import "context"

func keychainPassword(context.Context, string, string) (string, error) { return "", ErrDenied }

func unprotect([]byte) ([]byte, error) { return nil, ErrDenied }

func inUse(error) bool { return false }
