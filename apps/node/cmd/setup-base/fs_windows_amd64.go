//go:build windows && amd64

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll") // Windows KnownDLL

const (
	fileReadAttributes  = 0x80
	driveFixed          = 3
	persistentACLs      = 0x8
	namedStreams        = 0x40000
	moveReplaceExisting = 0x1
	moveWriteThrough    = 0x8
)

func perUserBase() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	var elevation, n uint32
	const tokenElevation = 20
	if err := syscall.GetTokenInformation(token, tokenElevation, (*byte)(unsafe.Pointer(&elevation)), 4, &n); err != nil || n != 4 || elevation != 0 {
		return "", errors.New("run setup normally, not as administrator")
	}
	var system [32768]uint16
	sz, _, err := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&system[0])), uintptr(len(system)))
	if sz == 0 || sz >= uintptr(len(system)) {
		return "", fmt.Errorf("determine Windows system directory: %w", err)
	}
	// Load from the exact OS directory, never from the package or cwd.
	shell := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(system[:sz]), "shell32.dll"))
	getFolder := shell.NewProc("SHGetFolderPathW")
	if err := getFolder.Find(); err != nil {
		return "", err
	}
	var buf [260]uint16
	const csidlLocalAppData = 0x1c
	hr, _, _ := getFolder.Call(0, csidlLocalAppData, 0, 0, uintptr(unsafe.Pointer(&buf[0])))
	if hr != 0 {
		return "", errors.New("Windows Local AppData location is unavailable")
	}
	base := syscall.UTF16ToString(buf[:])
	if env := os.Getenv("LOCALAPPDATA"); env == "" || !strings.EqualFold(filepath.Clean(env), base) {
		return "", errors.New("LOCALAPPDATA must match the current Windows user's known folder")
	}
	return base, nil
}

// Win32 recognizes DOS device names before the first extension, even on
// otherwise local paths. Check lexically without attempting to open the path.
func reservedDOSComponent(part string) bool {
	stem, _, _ := strings.Cut(part, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := stem[3:]
		return len(suffix) == 1 && suffix[0] >= '0' && suffix[0] <= '9' || suffix == "¹" || suffix == "²" || suffix == "³"
	}
	return false
}

// Strict drive-letter paths only; do not consult UNC, mapped, ADS, reserved
// device names, or logical traversal components. Refuse ambiguous Win32 names.
func localPath(path string) (string, []string, error) {
	if len(path) < 3 || path[1] != ':' || path[2] != '\\' ||
		!((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) ||
		strings.ContainsAny(path[2:], "\x00/:") {
		return "", nil, errors.New("an absolute local drive-letter path is required")
	}
	var parts []string
	if len(path) > 3 {
		parts = strings.Split(path[3:], `\`)
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || !filepath.IsLocal(part) || reservedDOSComponent(part) || strings.TrimRight(part, ". ") != part {
			return "", nil, errors.New("invalid or ambiguous Windows path component")
		}
	}
	return path[:3], parts, nil
}

func volume(path string, install bool) (uint32, error) {
	root, _, err := localPath(path)
	if err != nil {
		return 0, err
	}
	p, _ := syscall.UTF16PtrFromString(root)
	kind, _, _ := kernel.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(p)))
	if kind != driveFixed && (install || (kind != 2 && kind != 5 && kind != 6)) {
		return 0, errors.New("a supported local drive is required; network drives are not used")
	}
	var flags uint32
	r, _, err := kernel.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(p)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, 0)
	if r == 0 {
		return 0, err
	}
	if install && flags&(persistentACLs|namedStreams) != persistentACLs|namedStreams {
		return 0, errors.New("the install drive must support Windows ACLs and named streams (e.g. NTFS)")
	}
	return flags, nil
}

func openPlain(path string, directory bool, access, share, creation uint32) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	flags := uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := syscall.CreateFile(p, access, share, nil, creation, flags, 0)
	if err != nil {
		return nil, err
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		(!directory && info.NumberOfLinks != 1) {
		_ = syscall.CloseHandle(h)
		return nil, errors.New("path must be a plain directory or single-link file")
	}
	return os.NewFile(uintptr(h), path), nil
}

// Keep canonical ancestors open with no SHARE_DELETE while operating below
// them. OPEN_REPARSE_POINT applies to each component, not just the final leaf.
func holdDir(path string) (func(), error) {
	root, parts, err := localPath(path)
	if err != nil {
		return nil, err
	}
	var opened []*os.File
	closeAll := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}
	current := root
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			current = filepath.Join(current, parts[i])
		}
		f, err := openPlain(current, true, fileReadAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, syscall.OPEN_EXISTING)
		if err != nil {
			closeAll()
			return nil, err
		}
		opened = append(opened, f)
	}
	return closeAll, nil
}

// Caller must hold the checked parent; no recursive mkdir into untrusted paths.
func appFolder(parent, name string, create bool) (string, func(), error) {
	path := filepath.Join(parent, name)
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
	}
	release, err := holdDir(path)
	return path, release, err
}

func lifecycleLock(base string, create bool) (*os.File, func(), error) {
	dir, release, err := appFolder(base, "AetherHubNode", create)
	if err != nil {
		return nil, nil, err
	}
	mode := uint32(syscall.OPEN_EXISTING)
	if create {
		mode = syscall.OPEN_ALWAYS
	}
	f, err := openPlain(filepath.Join(dir, "base-lifecycle.lock"), false, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, mode)
	if err != nil {
		release()
		return nil, nil, fmt.Errorf("cannot acquire lifecycle lock; close the Node window and other setup operations: %w", err)
	}
	return f, release, nil
}

func moveAtomic(from, to string, replace bool) error {
	a, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	flags := uintptr(moveWriteThrough)
	if replace {
		flags |= moveReplaceExisting
	}
	r, _, err := kernel.NewProc("MoveFileExW").Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), flags)
	if r == 0 {
		return err
	}
	return nil
}

func deleteFile(path string) error {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syscall.DeleteFile(ptr)
}
