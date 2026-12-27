package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// guiForgetLocal has no API client. It must be called only by the explicit
// local confirmation in the base GUI. Account revocation remains a separate
// browser or machine action; successful local removal never implies it.
func guiForgetLocal(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, err := platformBase()
	if err != nil {
		return err
	}
	profile := endpointDirectory(guiProfileDirectory)
	return forgetProfileCredential(ctx, filepath.Join(base, profile), profile, desktopNode.resetIdentity)
}

func holdCredentialParents(dir string) (func(), error) {
	vol := filepath.VolumeName(dir)
	if len(vol) != 2 || vol[1] != ':' || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errCredential
	}
	root := vol + `\`
	rootUTF16, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return nil, errCredential
	}
	getDriveType := kernel32.NewProc("GetDriveTypeW")
	if getDriveType.Find() != nil {
		return nil, errCredential
	}
	kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(rootUTF16)))
	if kind != 3 { // DRIVE_FIXED; no network/removable drive available here.
		return nil, errCredential
	}
	parts := strings.Split(dir[len(root):], `\`)
	var handles []syscall.Handle
	release := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = syscall.CloseHandle(handles[i])
		}
	}
	path := root
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			if parts[i] == "" || parts[i] == "." || parts[i] == ".." || strings.ContainsAny(parts[i], ":/\x00") || strings.TrimRight(parts[i], " .") != parts[i] {
				release()
				return nil, errCredential
			}
			path = filepath.Join(path, parts[i])
		}
		p, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			release()
			return nil, errCredential
		}
		const fileReadAttributes = 0x80
		h, err := syscall.CreateFile(p, fileReadAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING,
			syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			release()
			return nil, errCredential
		}
		handles = append(handles, h)
		var info syscall.ByHandleFileInformation
		if syscall.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 ||
			info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			release()
			return nil, errCredential
		}
	}
	return release, nil
}

func forgetBaseCredential(ctx context.Context, dir string) error {
	return forgetProfileCredential(ctx, dir, "AetherHubNode", nil)
}

func forgetProfileCredential(ctx context.Context, dir, profile string, onForgotten func()) (errResult error) {
	if (profile != "AetherHubNode" && profile != endpointDirectory(guiProfileDirectory)) || filepath.Base(dir) != profile || ctx.Err() != nil {
		return errCredential
	}
	release, err := holdCredentialParents(dir)
	if err != nil {
		return err
	}
	defer release()
	lock, err := localNodeLock(dir)
	if err != nil {
		return errBaseBusy
	}
	defer lock.Close()
	defer func() {
		if errResult == nil && onForgotten != nil {
			onForgotten()
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	path := filepath.Join(dir, credName)
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return errCredential
	}
	const deleteAccess, fileReadAttributes = 0x10000, 0x80
	h, err := syscall.CreateFile(p, deleteAccess|fileReadAttributes, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil // already absent, no remote assertion
	}
	if err != nil {
		return errCredential
	}
	defer func() {
		if h != syscall.InvalidHandle {
			_ = syscall.CloseHandle(h)
		}
	}()
	kind, err := syscall.GetFileType(h)
	var info syscall.ByHandleFileInformation
	if err != nil || kind != syscall.FILE_TYPE_DISK || syscall.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return errCredential
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Remove the already checked exact object by handle. Do not read its
	// secret, follow a reparse target, or unlink a replacement pathname.
	remove := kernel32.NewProc("SetFileInformationByHandle")
	if remove.Find() != nil {
		return errCredential
	}
	const fileDispositionInfo = 4
	flag := byte(1) // FILE_DISPOSITION_INFO has one BOOLEAN DeleteFile.
	ok, _, _ := remove.Call(uintptr(h), fileDispositionInfo, uintptr(unsafe.Pointer(&flag)), unsafe.Sizeof(flag))
	if ok == 0 {
		return errCredential
	}
	err = syscall.CloseHandle(h)
	h = syscall.InvalidHandle
	if err != nil {
		return errCredential
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errCredential
	}
	return nil
}
