//go:build !windows

package devicewatch

func NewMTPProbe() MTPProbe { return NewSysfsMTPProbe() }
