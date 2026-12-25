//go:build !linux

package opsanalytics

import (
	"errors"
	"os"
)

func lockDirectory(*os.File) error {
	return errors.New("本地事件 WAL 目前只支持 Linux")
}
