package library

import "golang.org/x/sys/unix"

func closeUnix(fd int) error { return unix.Close(fd) }
