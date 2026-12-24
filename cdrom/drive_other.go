//go:build !linux

package cdrom

import (
	"errors"
	"runtime"
)

// DefaultDevice is the drive used when given no device.
const DefaultDevice = ""

var errUnsupported = errors.New("driving a CD drive is not supported on " + runtime.GOOS)

// Read is only implemented on Linux. Elsewhere, use Parse with a TOC read by
// another tool.
func Read(string) (*TOC, error) {
	return nil, errUnsupported
}

// Eject is only implemented on Linux.
func Eject(string) error {
	return errUnsupported
}

// SetSpeed is only implemented on Linux.
func SetSpeed(string, int) error {
	return errUnsupported
}
