//go:build !linux

package at

import "errors"

// Open works on the phone only.
func Open(string) (*Port, error) { return nil, errors.New("the modem is on the phone") }
