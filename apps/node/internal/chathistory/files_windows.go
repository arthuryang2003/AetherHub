package chathistory

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	readAttributes   = 0x80
	deleteAccess     = 0x10000
	readControl      = 0x20000
	fileShareAll     = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	writeThrough     = 0x80000000
	sharingViolation = syscall.Errno(32)

	stageName = "pending.v1"
	lockName  = "account.lock"
)

var kernel = syscall.NewLazyDLL("kernel32.dll") // Windows KnownDLL

var (
	freeLocal  = kernel.NewProc("LocalFree")
	systemDir  = kernel.NewProc("GetSystemDirectoryW")
	driveType  = kernel.NewProc("GetDriveTypeW")
	volumeInfo = kernel.NewProc("GetVolumeInformationW")
	setInfo    = kernel.NewProc("SetFileInformationByHandle")

	advapi      = syscall.NewLazyDLL("advapi32.dll") // Windows KnownDLL
	parseSDDL   = advapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	getSecurity = advapi.NewProc("GetSecurityInfo")
	getControl  = advapi.NewProc("GetSecurityDescriptorControl")
	getDACL     = advapi.NewProc("GetSecurityDescriptorDacl")
	getACLInfo  = advapi.NewProc("GetAclInformation")
	equalSID    = advapi.NewProc("EqualSid")
)

func systemLibrary(name string) (*syscall.LazyDLL, error) {
	var dir [32768]uint16
	n, _, _ := systemDir.Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return nil, ErrUnavailable
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), name)), nil
}

func localBase() (string, error) {
	shell, err := systemLibrary("shell32.dll")
	if err != nil {
		return "", err
	}
	folder := shell.NewProc("SHGetFolderPathW")
	if folder.Find() != nil {
		return "", ErrUnavailable
	}
	const csidlLocalAppData = 0x1c
	var buf [260]uint16
	result, _, _ := folder.Call(0, csidlLocalAppData, 0, 0, uintptr(unsafe.Pointer(&buf[0])))
	if result != 0 {
		return "", ErrUnavailable
	}
	return syscall.UTF16ToString(buf[:]), nil
}

// Only fixed local NTFS drive-letter paths are accepted. After validating
// every component, use the extended prefix for canonical long paths.
func baseParts(path string) (string, []string, error) {
	if len(path) < 4 || path[1:3] != `:\` || strings.ContainsAny(path[3:], "\x00:/*?<>|\"") ||
		!((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) {
		return "", nil, ErrUnsafe
	}
	parts := strings.Split(path[3:], `\`)
	for _, part := range parts {
		if part == "" || !filepath.IsLocal(part) || strings.TrimRight(part, " .") != part {
			return "", nil, ErrUnsafe
		}
	}
	root := path[:3]
	p, _ := syscall.UTF16PtrFromString(root)
	kind, _, _ := driveType.Call(uintptr(unsafe.Pointer(p)))
	if kind != 3 { // DRIVE_FIXED
		return "", nil, ErrUnsafe
	}
	var fs [32]uint16
	result, _, _ := volumeInfo.Call(uintptr(unsafe.Pointer(p)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&fs[0])), uintptr(len(fs)))
	if result == 0 || syscall.UTF16ToString(fs[:]) != "NTFS" {
		return "", nil, ErrUnsafe
	}
	return root, parts, nil
}

func widePath(path string) (*uint16, error) {
	return syscall.UTF16PtrFromString(`\\?\` + path)
}

type privateSecurity struct {
	owner *syscall.SID
	sd    unsafe.Pointer
	acl   []byte
}

func newPrivateSecurity() (*privateSecurity, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return nil, ErrUnavailable
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, ErrUnavailable
	}
	owner := user.User.Sid
	sid, err := owner.String()
	if err != nil {
		return nil, ErrUnavailable
	}
	// Each owned entry has an explicit, protected DACL for this user and
	// SYSTEM. A pre-existing permissive entry is rejected on its open handle.
	sddl, err := syscall.UTF16PtrFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")(A;;FA;;;SY)")
	if err != nil {
		return nil, ErrUnavailable
	}
	var sd unsafe.Pointer
	ok, _, _ := parseSDDL.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 || sd == nil {
		return nil, ErrUnavailable
	}
	var present, defaulted int32
	var acl unsafe.Pointer
	ok, _, _ = getDACL.Call(uintptr(sd), uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&acl)), uintptr(unsafe.Pointer(&defaulted)))
	aces := aclEntries(acl)
	if ok == 0 || present == 0 || len(aces) == 0 {
		freeLocal.Call(uintptr(sd))
		return nil, ErrUnavailable
	}
	return &privateSecurity{owner: owner, sd: sd, acl: aces}, nil
}

func aclEntries(acl unsafe.Pointer) []byte {
	if acl == nil {
		return nil
	}
	var info [3]uint32 // ACL_SIZE_INFORMATION, second field is AclBytesInUse.
	ok, _, _ := getACLInfo.Call(uintptr(acl), uintptr(unsafe.Pointer(&info[0])), unsafe.Sizeof(info), 2)
	const aclHeader = 8
	if ok == 0 || info[1] <= aclHeader || info[1] > 65535 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Add(acl, aclHeader)), int(info[1])-aclHeader)
}

func (s *privateSecurity) validate(h syscall.Handle) bool {
	const ownerAndDACL = 0x5
	var sd, owner, acl unsafe.Pointer
	status, _, _ := getSecurity.Call(uintptr(h), 1, ownerAndDACL, uintptr(unsafe.Pointer(&owner)), 0,
		uintptr(unsafe.Pointer(&acl)), 0, uintptr(unsafe.Pointer(&sd)))
	if status != 0 || sd == nil {
		return false
	}
	defer freeLocal.Call(uintptr(sd))
	if owner == nil || acl == nil {
		return false
	}
	same, _, _ := equalSID.Call(uintptr(unsafe.Pointer(s.owner)), uintptr(owner))
	var control uint16
	var revision uint32
	ok, _, _ := getControl.Call(uintptr(sd), uintptr(unsafe.Pointer(&control)), uintptr(unsafe.Pointer(&revision)))
	return same != 0 && ok != 0 && control&0x1000 != 0 && bytes.Equal(aclEntries(acl), s.acl)
}

func (s *privateSecurity) attributes() syscall.SecurityAttributes {
	var a syscall.SecurityAttributes
	a.Length = uint32(unsafe.Sizeof(a))
	a.SecurityDescriptor = uintptr(s.sd)
	return a
}

func openPlain(path string, directory bool, access, share, mode, flags uint32, security *privateSecurity) (*os.File, error) {
	p, err := widePath(path)
	if err != nil {
		return nil, ErrUnsafe
	}
	flags |= syscall.FILE_FLAG_OPEN_REPARSE_POINT
	if directory {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
	}
	var sa *syscall.SecurityAttributes
	if security != nil {
		access |= readControl
		attributes := security.attributes()
		sa = &attributes
	}
	h, err := syscall.CreateFile(p, access|readAttributes, share, sa, mode, flags, 0)
	runtime.KeepAlive(security)
	if err != nil {
		return nil, err
	}
	kind, typeErr := syscall.GetFileType(h)
	var info syscall.ByHandleFileInformation
	if typeErr != nil || kind != syscall.FILE_TYPE_DISK || syscall.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		(!directory && info.NumberOfLinks != 1) ||
		(security != nil && !security.validate(h)) {
		_ = syscall.CloseHandle(h)
		return nil, ErrUnsafe
	}
	return os.NewFile(uintptr(h), path), nil
}

type privateDir struct {
	path     string
	security *privateSecurity
}

func (s *Store) withLock(ctx context.Context, action func(privateDir) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, parts, err := baseParts(s.base)
	if err != nil {
		return err
	}
	security, err := newPrivateSecurity()
	if err != nil {
		return err
	}
	defer freeLocal.Call(uintptr(security.sd))

	// Pin all ancestors without sharing delete. OPEN_REPARSE_POINT applies
	// to the leaf only, so check each component before descending.
	const dirShare = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE
	base, err := openPlain(root, true, 0, dirShare, syscall.OPEN_EXISTING, 0, nil)
	if err != nil {
		return pathFailure(err)
	}
	defer base.Close()
	dir := root
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		f, err := openPlain(dir, true, 0, dirShare, syscall.OPEN_EXISTING, 0, nil)
		if err != nil {
			return pathFailure(err)
		}
		defer f.Close()
	}
	for _, part := range []string{archiveFolder, accountDirName(s.account)} {
		dir = filepath.Join(dir, part)
		p, err := widePath(dir)
		if err != nil {
			return ErrUnsafe
		}
		sa := security.attributes()
		if err := syscall.CreateDirectory(p, &sa); err != nil && !errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
			return pathFailure(err)
		}
		f, err := openPlain(dir, true, 0, dirShare, syscall.OPEN_EXISTING, 0, security)
		if err != nil {
			return pathFailure(err)
		}
		defer f.Close()
	}

	d := privateDir{dir, security}
	lock, err := d.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	return action(d)
}

func (d privateDir) lock(ctx context.Context) (*os.File, error) {
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	retry := time.NewTicker(15 * time.Millisecond)
	defer retry.Stop()
	for {
		f, err := openPlain(filepath.Join(d.path, lockName), false, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, syscall.OPEN_ALWAYS, 0, d.security)
		if !errors.Is(err, sharingViolation) {
			if err != nil {
				return nil, pathFailure(err)
			}
			return f, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, ErrBusy
		case <-retry.C:
		}
	}
}

func pathFailure(err error) error {
	if errors.Is(err, ErrUnsafe) {
		return ErrUnsafe
	}
	return ErrUnavailable
}

func (d privateDir) file(name string, access, share, mode, flags uint32) (*os.File, error) {
	return openPlain(filepath.Join(d.path, name), false, access, share, mode, flags, d.security)
}

func (d privateDir) exists(name string) (bool, error) {
	f, err := d.file(name, 0, fileShareAll, syscall.OPEN_EXISTING, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, pathFailure(err)
	}
	return true, pathClose(f)
}

func (d privateDir) read(name string, limit int) ([]byte, error) {
	f, err := d.file(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil, errMissing
	}
	if err != nil {
		return nil, pathFailure(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, ErrUnavailable
	}
	if info.Size() <= 0 || info.Size() > int64(limit) {
		return nil, ErrCorrupt
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	if int64(len(data)) != info.Size() {
		return nil, ErrCorrupt
	}
	return data, nil
}

func (d privateDir) remove(name string) error {
	f, err := d.file(name, deleteAccess, 0, syscall.OPEN_EXISTING, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return pathFailure(err)
	}
	// FILE_DISPOSITION_INFO removes the exact checked object by handle.
	flag := byte(1)
	ok, _, _ := setInfo.Call(f.Fd(), 4, uintptr(unsafe.Pointer(&flag)), unsafe.Sizeof(flag))
	closeErr := pathClose(f)
	if ok == 0 {
		return ErrUnavailable
	}
	return closeErr
}

func pathClose(f *os.File) error {
	if f.Close() != nil {
		return ErrUnavailable
	}
	return nil
}

func (d privateDir) replace(name string, data []byte) error {
	if _, err := d.exists(name); err != nil {
		return err
	}
	f, err := d.file(stageName, syscall.GENERIC_WRITE|deleteAccess, 0, syscall.CREATE_NEW, writeThrough)
	if err != nil {
		return pathFailure(err)
	}
	renamed := false
	defer func() {
		if !renamed {
			flag := byte(1)
			_, _, _ = setInfo.Call(f.Fd(), 4, uintptr(unsafe.Pointer(&flag)), unsafe.Sizeof(flag))
			_ = f.Close()
		}
	}()
	if _, err := f.Write(data); err != nil || f.Sync() != nil {
		return ErrUnavailable
	}
	if err := renameHandle(f, filepath.Join(d.path, name)); err != nil {
		return err
	}
	renamed = true
	// Flush before acknowledging. Once the rename succeeds, an error can
	// mean the change committed. The caller may retry with the original ID.
	flushErr := f.Sync()
	closeErr := pathClose(f)
	if flushErr != nil {
		return ErrUnavailable
	}
	return closeErr
}

func renameHandle(f *os.File, target string) error {
	type fileRenameInfo struct {
		replace uint32 // union of BOOLEAN and DWORD
		root    syscall.Handle
		length  uint32
		name    [1]uint16
	}
	name, err := syscall.UTF16FromString(`\\?\` + target)
	if err != nil {
		return ErrUnsafe
	}
	var header fileRenameInfo
	offset := int(unsafe.Offsetof(header.name))
	buffer := make([]byte, offset+len(name)*2)
	info := (*fileRenameInfo)(unsafe.Pointer(&buffer[0]))
	info.replace = 1
	info.length = uint32((len(name) - 1) * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buffer[offset])), len(name)), name)
	ok, _, _ := setInfo.Call(f.Fd(), 3, uintptr(unsafe.Pointer(info)), uintptr(len(buffer)))
	runtime.KeepAlive(f)
	if ok == 0 {
		return ErrUnavailable
	}
	return nil
}
