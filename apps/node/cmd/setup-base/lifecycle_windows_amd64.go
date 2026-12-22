//go:build windows && amd64

package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	exeName     = "AetherHubNode.exe"
	ownerStream = ":AetherHubNodeBaseOwner.v1"
	zoneStream  = ":Zone.Identifier"
	ownerHeader = "AetherHub Node Base Setup/v1\n"
	maxPackage  = 128 << 20
	maxZone     = 4096
)

var errForeign = errors.New("target is not a verified setup-owned app; refusing to overwrite or remove it")
var errBinaryRetainedStartupOff = errors.New("startup is off; app binary could not be removed (close it first)")

type pin struct {
	size int64
	hash [sha256.Size]byte
}

func validSize(size int64) bool { return size > 0 && size <= maxPackage }

func (p pin) receipt() []byte {
	return []byte(fmt.Sprintf("%s%d\n%x\n", ownerHeader, p.size, p.hash))
}

func readReceipt(b []byte) (pin, error) {
	var p pin
	parts := strings.Split(string(b), "\n")
	if len(parts) != 4 || parts[0]+"\n" != ownerHeader || len(parts[2]) != sha256.Size*2 || parts[3] != "" {
		return p, errForeign
	}
	var err error
	if p.size, err = strconv.ParseInt(parts[1], 10, 64); err != nil || !validSize(p.size) {
		return pin{}, errForeign
	}
	if _, err := hex.Decode(p.hash[:], []byte(parts[2])); err != nil || !bytes.Equal(p.receipt(), b) {
		return pin{}, errForeign
	}
	return p, nil
}

func verifyCopy(from io.Reader, to io.Writer, expected pin) error {
	if !validSize(expected.size) {
		return errors.New("invalid package size")
	}
	h := sha256.New()
	// Limit the destination to the reviewed size even if the package is too big.
	n, err := io.Copy(io.MultiWriter(to, h), io.LimitReader(from, expected.size))
	if err != nil {
		return err
	}
	var extra [1]byte
	more, end := io.ReadFull(from, extra[:])
	if n != expected.size || more != 0 || end != io.EOF || !bytes.Equal(h.Sum(nil), expected.hash[:]) {
		return errors.New("package size or SHA-256 mismatch")
	}
	return nil
}

// The trust anchor is the operator-reviewed size/hash. Build metadata and PE
// checks only enforce this installer's product, architecture and GUI scope.
func verifyGUI(f io.ReaderAt, size int64) error {
	var dos [64]byte
	if _, err := f.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return errors.New("package is not a Windows executable")
	}
	off := int64(binary.LittleEndian.Uint32(dos[60:]))
	var header [94]byte // signature + COFF + optional header through Subsystem
	if off < int64(len(dos)) || off > size-int64(len(header)) {
		return errors.New("invalid Windows executable header")
	}
	if _, err := f.ReadAt(header[:], off); err != nil || string(header[:4]) != "PE\x00\x00" ||
		binary.LittleEndian.Uint16(header[4:]) != 0x8664 ||
		binary.LittleEndian.Uint16(header[20:]) < 70 ||
		binary.LittleEndian.Uint16(header[22:])&0x2002 != 0x0002 ||
		binary.LittleEndian.Uint16(header[24:]) != 0x20b ||
		binary.LittleEndian.Uint16(header[92:]) != 2 {
		return errors.New("package is not a Windows amd64 GUI executable")
	}
	info, err := buildinfo.Read(f)
	if err != nil || info.Path != "aetherhub/node" {
		return errors.New("package is not the AetherHub Node base GUI build")
	}
	var goos, arch, tags string
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS":
			goos = s.Value
		case "GOARCH":
			arch = s.Value
		case "-tags":
			tags = s.Value
		}
	}
	// No maintained/third-party build profiles are accepted by this setup.
	if goos != "windows" || arch != "amd64" || tags != "aetherhub_node_gui" {
		return errors.New("package must be built with only the aetherhub_node_gui build tag for Windows amd64")
	}
	return nil
}

func writeStream(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func readStream(path string, bound int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, bound+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > bound {
		return nil, errors.New("package stream exceeds safe limit")
	}
	return b, nil
}

func owned(exe string) (pin, error) {
	f, err := openPlain(exe, false, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
	if err != nil {
		return pin{}, err
	}
	defer f.Close()
	b, err := readStream(exe+ownerStream, 128)
	if err != nil {
		return pin{}, errForeign
	}
	p, err := readReceipt(b)
	if err != nil || verifyCopy(f, io.Discard, p) != nil {
		return pin{}, errForeign
	}
	return p, nil
}

func openLocalSetupFile(source string) (io.Reader, []byte, func(), error) {
	flags, err := volume(source, false)
	if err != nil {
		return nil, nil, nil, err
	}
	release, err := holdDir(filepath.Dir(source))
	if err != nil {
		return nil, nil, nil, err
	}
	f, err := openPlain(source, false, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
	if err != nil {
		release()
		return nil, nil, nil, fmt.Errorf("open exact local setup input: %w", err)
	}
	closeSource := func() { _ = f.Close(); release() }
	var zone []byte
	// Byte-copying a downloaded executable must not remove its Windows
	// origin classification. Preserve Mark-of-the-Web when the source has it.
	if flags&namedStreams != 0 {
		zone, err = readStream(source+zoneStream, maxZone)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			closeSource()
			return nil, nil, nil, fmt.Errorf("preserve package origin classification: %w", err)
		}
	}
	return f, zone, closeSource, nil
}

func prepare(dir string, c command) (string, func(), error) {
	var r io.Reader
	var zone []byte
	var closeSource func()
	var err error
	if c.bundle != nil {
		r, zone, closeSource, err = openEmbeddedPackage(c)
	} else {
		r, zone, closeSource, err = openLocalSetupFile(c.pkg)
	}
	if err != nil {
		return "", nil, err
	}
	defer closeSource()
	stage, err := os.CreateTemp(dir, ".node-base-stage-*")
	if err != nil {
		return "", nil, err
	}
	path := stage.Name()
	cleanup := func() { _ = deleteFile(path) }
	if err = verifyCopy(r, stage, c.pin); err == nil {
		err = verifyGUI(stage, c.pin.size)
	}
	if err == nil {
		err = stage.Sync()
	}
	err = errors.Join(err, stage.Close())
	if err == nil && zone != nil {
		err = writeStream(path+zoneStream, zone)
	}
	if err == nil {
		err = writeStream(path+ownerStream, c.pin.receipt())
	}
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("verify local package before activation: %w", err)
	}
	if p, err := owned(path); err != nil || p != c.pin {
		cleanup()
		return "", nil, errors.New("verification of staged bytes or receipt failed")
	}
	return path, cleanup, nil
}

// apply has one mutation of the public name per operation. All verification
// and staging precede it. No post-activation operation can fail the update;
// the owner receipt travels with the file, never as a separate rename.
func apply(base string, c command) (string, error) {
	return applyWithLogin(base, c, windowsLoginStore{})
}

func applyWithLogin(base string, c command, login loginStore) (string, error) {
	create := c.operation == "install"
	switch c.operation {
	case "install", "update", "rollback", "uninstall":
	default:
		return "", errors.New("unsupported lifecycle operation")
	}
	if _, err := volume(base, true); err != nil {
		return "", err
	}
	baseRelease, err := holdDir(base)
	if err != nil {
		return "", err
	}
	defer baseRelease()
	lock, lockRelease, err := lifecycleLock(base, create)
	if err != nil {
		return "", err
	}
	defer lockRelease()
	defer lock.Close()
	root, releaseRoot, err := appFolder(base, "AetherHub", create)
	if err != nil {
		return "", err
	}
	defer releaseRoot()
	dir, releaseDir, err := appFolder(root, "NodeBaseApp", create)
	if err != nil {
		return "", err
	}
	defer releaseDir()
	exe := filepath.Join(dir, exeName)
	if create {
		// An orphaned launcher from an earlier/manual removal must not be
		// re-armed by a fresh installation. Require a separate, explicit off.
		expected, err := loginCommand(base)
		if err != nil {
			return "", err
		}
		active, err := loginStatus(login, expected)
		if err != nil {
			return "", err
		}
		if active {
			return "", errors.New("a login launch entry is already configured; turn it off before a fresh installation")
		}
	}
	if c.operation == "uninstall" {
		if _, err := owned(exe); err != nil {
			return "", fmt.Errorf("verify existing app before uninstall: %w", err)
		}
		// Revoke only the exact own launch-at-login entry first. Never leave a
		// permitted launcher pointing at a future unrelated binary with this name.
		// If the following unlink fails, startup stays off and the app remains.
		expected, err := loginCommand(base)
		if err != nil {
			return "", err
		}
		if err := updateLogin(login, expected, false); err != nil {
			return "", fmt.Errorf("startup state not safely cleared; app was not removed: %w", err)
		}
		if err := deleteFile(exe); err != nil {
			return "", fmt.Errorf("%w: %v", errBinaryRetainedStartupOff, err)
		}
		return exe, nil
	}
	path, cleanup, err := prepare(dir, c)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if !create {
		if _, err := owned(exe); err != nil {
			return "", fmt.Errorf("verify existing app before replacement: %w", err)
		}
	}
	if err := moveAtomic(path, exe, !create); err != nil {
		if create {
			return "", fmt.Errorf("atomic install failed; install will not overwrite an existing file: %w", err)
		}
		return "", fmt.Errorf("atomic replacement failed; the previous app remains in place: %w", err)
	}
	return exe, nil
}
