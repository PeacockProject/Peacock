//go:build !linux

package chroot

import "errors"

var errUnsupported = errors.New("chroot operations require Linux")

func Mount(string) error                   { return errUnsupported }
func Unmount(string) error                 { return errUnsupported }
func Enter(string, []string) error         { return errUnsupported }
func MountWithSudo(string) error           { return errUnsupported }
func UnmountWithSudo(string) error         { return errUnsupported }
func UnmountPathWithSudo(string) error     { return errUnsupported }
func EnterWithSudo(string, []string) error { return errUnsupported }
