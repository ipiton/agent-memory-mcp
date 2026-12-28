//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func lockFile(file *os.File, nonblocking bool) error {
	flags := syscall.LOCK_EX
	if nonblocking {
		flags |= syscall.LOCK_NB
	}
	return syscall.Flock(int(file.Fd()), flags)
}

func lockBusy(err error) bool { return errors.Is(err, syscall.EWOULDBLOCK) }

func detachedProcessAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
