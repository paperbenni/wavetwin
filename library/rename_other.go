//go:build !linux

package library

import (
	"errors"

	"golang.org/x/sys/unix"
)

func renameNoReplaceAt(sourceFD int, sourceName string, destFD int, destName string) error {
	if err := unix.Linkat(sourceFD, sourceName, destFD, destName, 0); err != nil {
		return err
	}
	if err := unix.Unlinkat(sourceFD, sourceName, 0); err != nil {
		_ = unix.Unlinkat(destFD, destName, 0)
		return err
	}
	return nil
}

var _ = errors.New
