package opsanalytics

import (
	"os"
	"syscall"
)

func lockDirectory(dir *os.File) error {
	return syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
