package main

import (
	"os"
	"syscall"
)

func platformBase() (string, error)      { return os.UserConfigDir() }
func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
func validPrivateInfo(i os.FileInfo, dir bool) bool {
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != uint32(os.Geteuid()) {
		return false
	}
	if dir {
		return i.IsDir() && i.Mode().Perm() == 0700
	}
	return i.Mode().IsRegular() && i.Mode().Perm() == 0600 && s.Nlink == 1
}
func openPrivate(path string) (*os.File, error) {
	fd, e := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}
