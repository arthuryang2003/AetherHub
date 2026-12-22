package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	openReparsePoint = 0x00200000
	fileReadAttrs    = 0x80
)

var k32 = syscall.NewLazyDLL("kernel32.dll") // Windows KnownDLL

// Guards each existing local parent from deletion or rename while the next
// component is opened. Never follow a junction, mount point, or other reparse
// tag. Holding input files without SHARE_WRITE protects the exact bytes read.
func guarded(path string, directory bool) (*os.File, func(), error) {
	volume := filepath.VolumeName(path)
	if !filepath.IsAbs(path) || len(volume) != 2 || volume[1] != ':' || strings.Contains(path[2:], ":") {
		return nil, nil, fmt.Errorf("a physical local drive path is required")
	}
	root := volume + `\`
	rootPtr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return nil, nil, err
	}
	driveType, _, _ := k32.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(rootPtr)))
	// Reject network/mapped volumes even when spelled as a drive letter.
	// Offline inputs may be on local removable, fixed, optical or RAM media.
	if driveType != 2 && driveType != 3 && driveType != 5 && driveType != 6 {
		return nil, nil, fmt.Errorf("a local non-network drive is required")
	}
	parts := []string{}
	if tail := strings.TrimPrefix(path, root); tail != "" {
		parts = strings.Split(tail, `\`)
	}
	all := []*os.File{}
	closeAll := func() {
		for i := len(all) - 1; i >= 0; i-- {
			_ = all[i].Close()
		}
	}
	current := root
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			leaf := parts[i]
			if leaf == "" || strings.HasSuffix(leaf, ".") || strings.HasSuffix(leaf, " ") {
				closeAll()
				return nil, nil, fmt.Errorf("ambiguous local path")
			}
			current = filepath.Join(current, leaf)
		}
		// The physical drive and each component were checked above; use
		// extended local syntax so fixed wheel paths do not hit MAX_PATH.
		p, err := syscall.UTF16PtrFromString(`\\?\` + current)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		wantDir := directory || i != len(parts)-1
		access, sharing := uint32(syscall.GENERIC_READ), uint32(syscall.FILE_SHARE_READ)
		if wantDir {
			access, sharing = fileReadAttrs|syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE
		}
		h, err := syscall.CreateFile(p, access, sharing, nil, syscall.OPEN_EXISTING, openReparsePoint|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		f := os.NewFile(uintptr(h), current)
		all = append(all, f)
		var info syscall.ByHandleFileInformation
		err = syscall.GetFileInformationByHandle(h, &info)
		if err != nil || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != wantDir || (!wantDir && info.NumberOfLinks != 1) {
			closeAll()
			return nil, nil, fmt.Errorf("not a plain %s: %s", map[bool]string{true: "directory", false: "single-link file"}[wantDir], current)
		}
	}
	return all[len(all)-1], closeAll, nil
}

func localACLVolume(path string) error {
	root := filepath.VolumeName(path) + `\`
	ptr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return err
	}
	r, _, _ := k32.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(ptr)))
	if r != 3 {
		return fmt.Errorf("install on a fixed local Windows drive")
	}
	var flags uint32
	r, _, e := k32.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(ptr)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, 0)
	if r == 0 {
		return e
	}
	if flags&8 == 0 {
		return fmt.Errorf("installation volume must support persistent Windows ACLs")
	}
	return nil
}

func systemPaths() (string, string, error) {
	get := func(proc string) (string, error) {
		var buf [32768]uint16
		n, _, e := k32.NewProc(proc).Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || n >= uintptr(len(buf)) {
			return "", fmt.Errorf("Windows system path unavailable: %v", e)
		}
		v := syscall.UTF16ToString(buf[:n])
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("invalid Windows system path")
		}
		return v, nil
	}
	root, err := get("GetSystemWindowsDirectoryW")
	if err != nil {
		return "", "", err
	}
	system, err := get("GetSystemDirectoryW")
	if err != nil {
		return "", "", err
	}
	if !strings.EqualFold(filepath.Join(root, "System32"), system) {
		return "", "", fmt.Errorf("unexpected Windows System32 location")
	}
	return root, system, nil
}

func privateStage(parent string) (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return "", err
	}
	_, system, err := systemPaths()
	if err != nil {
		return "", err
	}
	adv := syscall.NewLazyDLL(filepath.Join(system, "advapi32.dll"))
	proc := adv.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	if err := proc.Find(); err != nil {
		return "", err
	}
	// Apply a protected inheritable DACL at directory creation, not after
	// making the directory visible. No permissions granted to other users.
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return "", err
	}
	var sd uintptr
	r, _, e := proc.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 {
		return "", e
	}
	defer k32.NewProc("LocalFree").Call(sd)
	attrs := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: sd}
	for i := 0; i < 5; i++ {
		var nonce [12]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", err
		}
		path := filepath.Join(parent, fmt.Sprintf(".ah-%x", nonce))
		ptr, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return "", err
		}
		err = syscall.CreateDirectory(ptr, &attrs)
		runtime.KeepAlive(attrs)
		if err == nil {
			return path, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("could not allocate private staging directory")
}

func activateNew(src, dest string) error {
	a, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	// MoveFileW does not replace an existing file or directory. Staging
	// is a child of the destination's parent, so this is a same-volume move.
	return syscall.MoveFile(a, b)
}
