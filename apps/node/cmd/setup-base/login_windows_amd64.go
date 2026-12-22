//go:build windows && amd64

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unsafe"
)

const loginKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const loginValue = "AetherHubNodeBaseLauncherV1"

var errLoginForeign = errors.New("a different Windows startup entry uses the AetherHub name; it was not changed")
var errLoginUnverified = errors.New("login launch requires the verified per-user base installation")

// Neither the Run key nor the named value has a test override. Tests inject
// this interface; they never touch the Windows user's actual startup settings.
type loginStore interface {
	read() (value string, present bool, err error)
	write(value string) error
	remove() error
}

type windowsLoginStore struct{}

func loginCommand(base string) (string, error) {
	if _, _, err := localPath(base); err != nil {
		return "", errLoginUnverified
	}
	path := filepath.Join(base, "AetherHub", "NodeBaseApp", exeName)
	if strings.ContainsAny(path, `"%`) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", errLoginUnverified
	}
	value := `"` + path + `"`
	u, err := syscall.UTF16FromString(value)
	if err != nil || len(u) > syscall.MAX_PATH { // documented Run limit, including terminator
		return "", errLoginUnverified
	}
	return value, nil // exactly one absolute executable, with no argument or shell
}

func loginStatus(store loginStore, expected string) (bool, error) {
	current, has, err := store.read()
	if err != nil || !has {
		return false, err
	}
	if current != expected {
		return false, errLoginForeign
	}
	return true, nil
}

func updateLogin(store loginStore, expected string, enable bool) error {
	present, err := loginStatus(store, expected)
	if err != nil || present == enable {
		return err
	}
	if enable {
		err = store.write(expected)
	} else {
		err = store.remove()
	}
	if err != nil {
		return err
	}
	present, err = loginStatus(store, expected)
	if err != nil || present != enable {
		return errors.New("Windows did not confirm the requested startup change; check Windows Startup Apps")
	}
	return nil
}

func loginLaunchStatus(base string) (bool, error) {
	expected, err := loginCommand(base)
	if err != nil {
		return false, err
	}
	return loginStatus(windowsLoginStore{}, expected)
}

func setLoginLaunch(base string, enable bool) error {
	return setLoginLaunchWithStore(base, enable, windowsLoginStore{})
}

func setLoginLaunchWithStore(base string, enable bool, store loginStore) error {
	expected, err := loginCommand(base)
	if err != nil {
		return err
	}
	if _, err = volume(base, true); err != nil {
		return err
	}
	release, err := holdDir(base)
	if err != nil {
		return err
	}
	defer release()
	lock, releaseLockDir, err := lifecycleLock(base, false)
	if err != nil {
		return err
	}
	defer releaseLockDir()
	defer lock.Close()
	if !enable {
		// Let the user turn off an old exact entry even if the app file was
		// removed elsewhere. Neither the installation nor credentials change.
		return updateLogin(store, expected, false)
	}
	install := filepath.Join(base, "AetherHub", "NodeBaseApp")
	releaseInstall, err := holdDir(install)
	if err != nil {
		return errLoginUnverified
	}
	defer releaseInstall()
	if _, err := owned(filepath.Join(install, exeName)); err != nil {
		return errLoginUnverified
	}
	return updateLogin(store, expected, true)
}

func openLoginKey(access uint32) (syscall.Handle, error) {
	key, _ := syscall.UTF16PtrFromString(loginKey)
	var h syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, key, 0, access, &h)
	return h, err
}

func (windowsLoginStore) read() (string, bool, error) {
	h, err := openLoginKey(syscall.KEY_QUERY_VALUE)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.New("Windows startup settings are unavailable")
	}
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString(loginValue)
	var data [syscall.MAX_PATH]uint16
	var kind uint32
	n := uint32(unsafe.Sizeof(data))
	err = syscall.RegQueryValueEx(h, name, nil, &kind, (*byte)(unsafe.Pointer(&data[0])), &n)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", false, nil
	}
	if err != nil || kind != syscall.REG_SZ || n < 2 || n%2 != 0 || n > uint32(unsafe.Sizeof(data)) || data[n/2-1] != 0 {
		return "", false, errLoginForeign
	}
	for _, u := range data[:n/2-1] {
		if u == 0 {
			return "", false, errLoginForeign
		}
	}
	return syscall.UTF16ToString(data[:n/2]), true, nil
}

func loginWriteProc(sym string) (*syscall.Proc, func(), error) {
	var sys [32768]uint16
	n, _, _ := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&sys[0])), uintptr(len(sys)))
	if n == 0 || n >= uintptr(len(sys)) {
		return nil, nil, errors.New("Windows startup API is unavailable")
	}
	p, err := syscall.UTF16PtrFromString(filepath.Join(syscall.UTF16ToString(sys[:n]), "advapi32.dll"))
	if err != nil {
		return nil, nil, errors.New("Windows startup API is unavailable")
	}
	const searchSystem32 = 0x00000800
	h, _, _ := kernel.NewProc("LoadLibraryExW").Call(uintptr(unsafe.Pointer(p)), 0, searchSystem32)
	if h == 0 {
		return nil, nil, errors.New("Windows startup API is unavailable")
	}
	lib := syscall.DLL{Name: "advapi32.dll", Handle: syscall.Handle(h)}
	proc, err := lib.FindProc(sym)
	if err != nil {
		_ = lib.Release()
		return nil, nil, errors.New("Windows startup API is unavailable")
	}
	return proc, func() { _ = lib.Release() }, nil
}

func (windowsLoginStore) write(value string) error {
	// A missing or policy-blocked standard Run key is unavailable. Do not
	// create replacement keys/services or try a different startup mechanism.
	h, err := openLoginKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return errors.New("Windows startup settings do not allow this change")
	}
	defer syscall.RegCloseKey(h)
	proc, release, err := loginWriteProc("RegSetValueExW")
	if err != nil {
		return err
	}
	defer release()
	name, _ := syscall.UTF16PtrFromString(loginValue)
	data, err := syscall.UTF16FromString(value)
	if err != nil || len(data) == 0 || len(data) > syscall.MAX_PATH {
		return errLoginUnverified
	}
	result, _, _ := proc.Call(uintptr(h), uintptr(unsafe.Pointer(name)), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if result != 0 {
		return fmt.Errorf("Windows refused the startup setting: %w", syscall.Errno(result))
	}
	return nil
}

func (windowsLoginStore) remove() error {
	h, err := openLoginKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return errors.New("Windows startup settings do not allow this change")
	}
	defer syscall.RegCloseKey(h)
	proc, release, err := loginWriteProc("RegDeleteValueW")
	if err != nil {
		return err
	}
	defer release()
	name, _ := syscall.UTF16PtrFromString(loginValue)
	result, _, _ := proc.Call(uintptr(h), uintptr(unsafe.Pointer(name)))
	if result != 0 {
		return fmt.Errorf("Windows refused removing the startup setting: %w", syscall.Errno(result))
	}
	return nil
}
