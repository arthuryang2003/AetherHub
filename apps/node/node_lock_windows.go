package main

import (
	"os"
	"path/filepath"
	"syscall"
)

func localNodeLock(dir string) (*os.File, error) {
	return lockWindowsNodeFile(dir, "runner.lock")
}

func lockWindowsNodeFile(dir, name string) (*os.File, error) {
	path := filepath.Join(dir, name)
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return nil, errMediaUncertain
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, errMediaUncertain
	}
	f := os.NewFile(uintptr(h), path)
	i, e := f.Stat()
	var info syscall.ByHandleFileInformation
	if e != nil || !validPrivateInfo(i, false) || syscall.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 {
		_ = f.Close()
		return nil, errMediaUncertain
	}
	return f, nil
}
