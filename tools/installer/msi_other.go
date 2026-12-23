//go:build !windows

package main

import (
	"context"
	"errors"
)

var errWindowsOnly = errors.New("installers can be read and tested on Windows only")

func productCode(string) (string, error) { return "", errWindowsOnly }

func smoke(context.Context, release, bool) error { return errWindowsOnly }
