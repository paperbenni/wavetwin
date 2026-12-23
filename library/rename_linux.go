//go:build linux

package library

import (
	"errors"

	"golang.org/x/sys/unix"
)

func renameNoReplaceAt(sourceFD int, sourceName string, destFD int, destName string) error {
	err := unix.Renameat2(sourceFD, sourceName, destFD, destName, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EOPNOTSUPP) {
		return err
	}
	// Portable fallback: hardlink fails when the destination exists, then unlink
	// the source. Descriptors and no-follow semantics are preserved.
	if err := unix.Linkat(sourceFD, sourceName, destFD, destName, 0); err != nil {
		return err
	}
	if err := unix.Unlinkat(sourceFD, sourceName, 0); err != nil {
		_ = unix.Unlinkat(destFD, destName, 0)
		return err
	}
	return nil
}
