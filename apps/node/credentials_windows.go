package main

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	kernel32  = syscall.NewLazyDLL("kernel32.dll") // Windows known DLL
	localFree = kernel32.NewProc("LocalFree")
	systemDir = kernel32.NewProc("GetSystemDirectoryW")
)

type dataBlob struct {
	size uint32
	data *byte
}

func platformBase() (string, error) {
	s := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(s) {
		return "", errCredential
	}
	return s, nil
}
func validPrivateInfo(i os.FileInfo, dir bool) bool {
	// Go Lstat does not follow Windows reparse points; additionally reject all
	// reparse-tagged entries. DPAPI scopes confidentiality to this Windows user.
	s, ok := i.Sys().(*syscall.Win32FileAttributeData)
	if !ok || s.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	if dir {
		return i.IsDir()
	}
	return i.Mode().IsRegular()
}
func openPrivate(path string) (*os.File, error) {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), path), nil
}
func protect(b []byte) ([]byte, error)   { return dpapi("CryptProtectData", b) }
func unprotect(b []byte) ([]byte, error) { return dpapi("CryptUnprotectData", b) }
func dpapi(operation string, b []byte) ([]byte, error) {
	if len(b) == 0 || len(b) > credentialMax {
		return nil, errCredential
	}
	// Load the OS library by its exact Windows system-directory path, not
	// by searching the portable program's untrusted working directory.
	var dir [32768]uint16
	n, _, _ := systemDir.Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return nil, errCredential
	}
	dll := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), "crypt32.dll"))
	proc := dll.NewProc(operation)
	if err := proc.Find(); err != nil {
		return nil, errCredential
	}
	in := dataBlob{uint32(len(b)), &b[0]}
	var out dataBlob
	// No CRYPTPROTECT_LOCAL_MACHINE flag: current user only; no possible UI.
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(b)
	if ok == 0 || out.data == nil {
		return nil, errCredential
	}
	defer localFree.Call(uintptr(unsafe.Pointer(out.data)))
	if out.size == 0 || out.size > credentialMax {
		return nil, errCredential
	}
	return append([]byte(nil), unsafe.Slice(out.data, int(out.size))...), nil
}
