package main

import (
	"os"
	"path/filepath"
	"syscall"
)

func localNodeLock(dir string) (*os.File, error) {
	p := filepath.Join(dir, "runner.lock")
	fd, e := syscall.Open(p, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if e != nil {
		return nil, errMediaUncertain
	}
	f := os.NewFile(uintptr(fd), p)
	i, e := f.Stat()
	if e != nil || !validPrivateInfo(i, false) || syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = f.Close()
		return nil, errMediaUncertain
	}
	return f, nil
}
