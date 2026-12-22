//go:build windows && amd64 && aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	cudaSlotWorker = "AetherHubNode-InternalCUDA.exe"
	cudaSlotRecord = "active-slots"
	cudaSlotLock   = "setup.lock"
	cudaTreeLimit  = 16384
	cudaTreeDepth  = 32
)

// Base is the physical Local AppData AetherHub\CUDA folder. Release and the
// inventory trusted by Verify come from reviewed embedded inputs, never disk.
// Prepare must build the complete slot in its empty private staging directory.
// Preflight, when supplied, checks the entire inventory under the actual path.
type cudaSlots struct {
	Base, Release string
	Prepare       func(stage string) error
	Verify        func(slot, release string) error
	Preflight     func(path string) error
}

type cudaSlotRef struct{ Name, Release string }
type cudaSlotState struct{ Active, Previous cudaSlotRef }

func cudaValidRelease(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Strict, size-bounded syntax; no path, write permission, or verification
// derives from this routing record. Both references change in one rename.
func encodeCudaSlots(s cudaSlotState) string {
	ref := func(v cudaSlotRef) string {
		if v.Name == "" {
			return "-\n"
		}
		return v.Name + " " + v.Release + "\n"
	}
	return "AetherHub CUDA slots v1\n" + ref(s.Active) + ref(s.Previous)
}

func decodeCudaSlots(s string) (cudaSlotState, error) {
	part := strings.Split(s, "\n")
	if len(part) == 4 && part[0] == "AetherHub CUDA slots v1" && part[3] == "" {
		parse := func(line string) (cudaSlotRef, bool) {
			if line == "-" {
				return cudaSlotRef{}, true
			}
			n, release, ok := strings.Cut(line, " ")
			return cudaSlotRef{n, release}, ok && (n == "A" || n == "B") && cudaValidRelease(release)
		}
		a, aok := parse(part[1])
		p, pok := parse(part[2])
		if aok && pok && a.Name != "" && a.Name != p.Name {
			return cudaSlotState{a, p}, nil
		}
	}
	return cudaSlotState{}, errors.New("invalid CUDA active/previous record")
}

func cudaLocalPath(path string) bool {
	if len(path) < 4 || path[1:3] != `:\` || !((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) || filepath.Clean(path) != path {
		return false
	}
	for _, c := range strings.Split(path[3:], `\`) {
		if !cudaSlotLeaf(c) {
			return false
		}
	}
	return true
}

func cudaSlotLeaf(c string) bool {
	stem, _, _ := strings.Cut(c, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := stem[3:]
		if len([]rune(suffix)) == 1 && strings.Contains("0123456789¹²³", suffix) {
			return false
		}
	}
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if c == "" || c == "." || c == ".." || !filepath.IsLocal(c) || strings.ContainsAny(c, "/:\\<>\"|?*") || strings.TrimRight(c, ". ") != c {
		return false
	}
	for _, ch := range c {
		if ch < 32 {
			return false
		}
	}
	return true
}

func cudaSlotVolume(path string) error {
	if err := localACLVolume(path); err != nil {
		return err
	}
	p, err := syscall.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		return err
	}
	var flags uint32
	r, _, e := k32.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(p)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, 0)
	if r == 0 {
		return e
	}
	if flags&0x40000 == 0 {
		return errors.New("CUDA volume must preserve Windows named streams")
	}
	return nil
}

// Reject a pre-existing directory if it is not the protected owner/DACL that
// privateStage creates. Access at create time is private; there is no ACL repair.
func cudaPrivateSlotDir(f *os.File) error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	_, system, err := systemPaths()
	if err != nil {
		return err
	}
	adv := syscall.NewLazyDLL(filepath.Join(system, "advapi32.dll"))
	var sd uintptr
	const ownerAndDACL = 5
	const seFileObject = 1
	status, _, _ := adv.NewProc("GetSecurityInfo").Call(f.Fd(), seFileObject, ownerAndDACL, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd)))
	if status != 0 {
		return syscall.Errno(status)
	}
	defer k32.NewProc("LocalFree").Call(sd)
	var text *uint16
	var n uint32
	r, _, e := adv.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW").Call(sd, 1, ownerAndDACL, uintptr(unsafe.Pointer(&text)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return e
	}
	defer k32.NewProc("LocalFree").Call(uintptr(unsafe.Pointer(text)))
	if text == nil || n > 1024 || syscall.UTF16ToString(unsafe.Slice(text, int(n))) != "O:"+sid+"D:P(A;OICI;FA;;;"+sid+")" {
		return errors.New("CUDA directory is not owned privately by the current Windows user")
	}
	return nil
}

// Internal native calls use extended-length paths only after noncanonical,
// device, namespace, remote and traversal forms have already been excluded.
// The caller holds the guarded physical parent on the checked local volume.
func cudaSlotNativePath(path string) (*uint16, error) {
	if !cudaLocalPath(path) {
		return nil, errors.New("invalid physical CUDA path")
	}
	return syscall.UTF16PtrFromString(`\\?\` + path)
}

func cudaSlotOpen(path string, dir bool, access, share, create uint32) (*os.File, syscall.ByHandleFileInformation, error) {
	var info syscall.ByHandleFileInformation
	p, err := cudaSlotNativePath(path)
	if err != nil {
		return nil, info, err
	}
	flags := uint32(openReparsePoint)
	if dir {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := syscall.CreateFile(p, access, share, nil, create, flags, 0)
	if err != nil {
		return nil, info, err
	}
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
		_ = syscall.CloseHandle(h)
		return nil, info, fmt.Errorf("CUDA path is not a plain directory or single-link file: %s", path)
	}
	return os.NewFile(uintptr(h), path), info, nil
}

// A verified inventory accounts for unnamed file bytes and the reviewed Windows
// origin stream. Refuse other named data: deleting the file would erase it.
// Call only with a guarded object; use a small fixed buffer and never enumerate
// an unbounded set of untrusted stream names.
func cudaValidateSlotStreams(f *os.File, allowZone bool) error {
	const fileStreamInfo = 7
	var buf [512]byte
	r, _, err := k32.NewProc("GetFileInformationByHandleEx").Call(f.Fd(), fileStreamInfo, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		if errors.Is(err, syscall.ERROR_HANDLE_EOF) {
			return nil // e.g. an ordinary directory without alternate data
		}
		return err
	}
	const streamHeader = 24
	var defaultSeen, zoneSeen bool
	for off := 0; off <= len(buf)-streamHeader; {
		next := int(binary.LittleEndian.Uint32(buf[off:]))
		length := int(binary.LittleEndian.Uint32(buf[off+4:]))
		if length < 2 || length > len(buf)-off-streamHeader || length%2 != 0 {
			return errors.New("invalid CUDA stream metadata")
		}
		name := make([]uint16, length/2)
		for i := range name {
			name[i] = binary.LittleEndian.Uint16(buf[off+streamHeader+2*i:])
		}
		switch {
		case !defaultSeen && syscall.UTF16ToString(name) == "::$DATA":
			defaultSeen = true
		case allowZone && !zoneSeen && syscall.UTF16ToString(name) == ":Zone.Identifier:$DATA":
			zoneSeen = true
		default:
			return errors.New("unexpected named data on CUDA path")
		}
		if next == 0 {
			return nil
		}
		if next < streamHeader+length || next > len(buf)-off-streamHeader {
			return errors.New("invalid CUDA stream metadata offset")
		}
		off += next
	}
	return errors.New("invalid CUDA stream metadata")
}

func cudaExclusiveFile(parent, name string) (*os.File, error) {
	path := filepath.Join(parent, name)
	f, info, err := cudaSlotOpen(path, false, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, syscall.OPEN_ALWAYS)
	if err != nil {
		return nil, err
	}
	if info.FileSizeHigh != 0 || info.FileSizeLow != 0 {
		_ = f.Close()
		return nil, errors.New("unexpected nonempty CUDA lifecycle lock")
	}
	if err := cudaValidateSlotStreams(f, false); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (s cudaSlots) operate(create bool, fn func(state cudaSlotState, lifetime *os.File) error) error {
	app := filepath.Dir(s.Base)
	local := filepath.Dir(app)
	if !cudaValidRelease(s.Release) || s.Verify == nil || !cudaLocalPath(s.Base) || filepath.Base(s.Base) != "CUDA" || filepath.Base(app) != "AetherHub" {
		return errors.New("invalid reviewed CUDA lifecycle configuration")
	}
	if err := cudaSlotVolume(s.Base); err != nil {
		return err
	}
	_, closeLocal, err := guarded(local, true)
	if err != nil {
		return err
	}
	defer closeLocal()
	if create {
		if err := os.Mkdir(app, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	_, closeApp, err := guarded(app, true)
	if err != nil {
		return err
	}
	defer closeApp()
	if create {
		if _, err := os.Lstat(s.Base); errors.Is(err, os.ErrNotExist) {
			stage, err := privateStage(app)
			if err != nil {
				return err
			}
			defer os.Remove(stage) // empty only; never recursively clean an unknown path
			if err := activateNew(stage, s.Base); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	f, closeBase, err := guarded(s.Base, true)
	if err != nil {
		return err
	}
	defer closeBase()
	if err := cudaPrivateSlotDir(f); err != nil {
		return err
	}
	// Keep setup serialized even while Launch releases the runtime's lock to
	// let the new process acquire it. Neither lock is ever deleted.
	serial, err := cudaExclusiveFile(s.Base, cudaSlotLock)
	if err != nil {
		return fmt.Errorf("another CUDA setup operation may be running: %w", err)
	}
	defer serial.Close()
	config := filepath.Join(local, "AetherHubNode")
	if err := os.Mkdir(config, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	_, closeConfig, err := guarded(config, true)
	if err != nil {
		return err
	}
	defer closeConfig()
	lifetime, err := cudaExclusiveFile(config, "base-lifecycle.lock")
	if err != nil {
		return fmt.Errorf("close the Node window and other setup operations: %w", err)
	}
	defer lifetime.Close()
	state, err := s.readState()
	if err != nil {
		return err
	}
	return fn(state, lifetime)
}

func (s cudaSlots) readState() (cudaSlotState, error) {
	f, closeFile, err := guarded(filepath.Join(s.Base, cudaSlotRecord), false)
	if errors.Is(err, os.ErrNotExist) {
		return cudaSlotState{}, nil
	}
	if err != nil {
		return cudaSlotState{}, err
	}
	defer closeFile()
	if err := cudaExactSlotName(f.Name()); err != nil {
		return cudaSlotState{}, err
	}
	if err := cudaValidateSlotStreams(f, false); err != nil {
		return cudaSlotState{}, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 160))
	if err != nil {
		return cudaSlotState{}, err
	}
	return decodeCudaSlots(string(b))
}

func (s cudaSlots) writeState(before, after cudaSlotState) error {
	stage, err := privateStage(s.Base)
	if err != nil {
		return err
	}
	defer os.Remove(stage)
	_, closeStage, err := guarded(stage, true)
	if err != nil {
		return err
	}
	defer closeStage()
	from := filepath.Join(stage, cudaSlotRecord)
	to := filepath.Join(s.Base, cudaSlotRecord)
	f, _, err := cudaSlotOpen(from, false, syscall.GENERIC_WRITE, 0, syscall.CREATE_NEW)
	if err != nil {
		return err
	}
	defer os.Remove(from)
	_, writeErr := io.WriteString(f, encodeCudaSlots(after))
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	current, err := s.readState()
	if err != nil || current != before {
		return errors.New("CUDA active record changed during setup")
	}
	a, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	flags := uintptr(8) // MOVEFILE_WRITE_THROUGH on the same volume
	if before.Active.Name != "" {
		flags |= 1 // MOVEFILE_REPLACE_EXISTING
	}
	r, _, err := k32.NewProc("MoveFileExW").Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), flags)
	if r == 0 {
		return err
	}
	return nil
}

type cudaPinnedEntry struct {
	path  string
	f     *os.File
	info  syscall.ByHandleFileInformation
	isDir bool
}

type cudaPinnedSlot struct{ entries []cudaPinnedEntry }

func (p *cudaPinnedSlot) close() {
	for i := len(p.entries) - 1; i >= 0; i-- {
		_ = p.entries[i].f.Close()
	}
}

// Pin plain objects and the exact worker through external verification and
// launch. Verify must enforce the embedded exact inventory, including extras.
func (s cudaSlots) pin(path, release string) (*cudaPinnedSlot, error) {
	p := &cudaPinnedSlot{}
	worker := false
	var walk func(string, bool, int) error
	walk = func(path string, dir bool, depth int) error {
		if depth > cudaTreeDepth || len(p.entries) >= cudaTreeLimit {
			return errors.New("CUDA slot exceeds bounded tree limits")
		}
		share := uint32(syscall.FILE_SHARE_READ)
		if dir {
			share |= syscall.FILE_SHARE_WRITE
		}
		f, info, err := cudaSlotOpen(path, dir, syscall.GENERIC_READ, share, syscall.OPEN_EXISTING)
		if err != nil {
			return err
		}
		p.entries = append(p.entries, cudaPinnedEntry{path, f, info, dir})
		if err := cudaValidateSlotStreams(f, true); err != nil {
			return err
		}
		if !dir {
			if depth == 1 && filepath.Base(path) == cudaSlotWorker {
				worker = true
			}
			return nil
		}
		if depth == 0 {
			if err := cudaPrivateSlotDir(f); err != nil {
				return err
			}
		}
		for {
			children, err := f.ReadDir(32)
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			for _, child := range children {
				if !cudaSlotLeaf(child.Name()) {
					return errors.New("invalid CUDA slot entry")
				}
				if err := walk(filepath.Join(path, child.Name()), child.IsDir(), depth+1); err != nil {
					return err
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
		}
	}
	if err := walk(path, true, 0); err != nil {
		p.close()
		return nil, err
	}
	if !worker {
		p.close()
		return nil, errors.New("verified CUDA worker executable is missing")
	}
	if err := s.Verify(path, release); err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

// Delete by handle, after comparing identity to the verified snapshot, and
// never recursively discover and delete newly inserted entries. A directory
// made nonempty by an unknown object cannot be removed.
func cudaRemoveEntry(e cudaPinnedEntry) error {
	_ = e.f.Close()
	const deleteAccess = 0x10000
	f, now, err := cudaSlotOpen(e.path, e.isDir, deleteAccess|fileReadAttrs, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
	if err != nil {
		return err
	}
	defer f.Close()
	old := e.info
	if now.VolumeSerialNumber != old.VolumeSerialNumber || now.FileIndexHigh != old.FileIndexHigh || now.FileIndexLow != old.FileIndexLow || now.CreationTime != old.CreationTime || !e.isDir && (now.LastWriteTime != old.LastWriteTime || now.FileSizeHigh != old.FileSizeHigh || now.FileSizeLow != old.FileSizeLow) {
		return errors.New("CUDA path changed before removal")
	}
	if err := cudaValidateSlotStreams(f, filepath.Base(e.path) != cudaSlotRecord); err != nil {
		return err
	}
	const fileDispositionInfo = 4
	var remove byte = 1 // FILE_DISPOSITION_INFO has one BOOLEAN field.
	r, _, err := k32.NewProc("SetFileInformationByHandle").Call(f.Fd(), fileDispositionInfo, uintptr(unsafe.Pointer(&remove)), 1)
	if r == 0 {
		return err
	}
	return nil
}

func (p *cudaPinnedSlot) remove() error {
	for i := len(p.entries) - 1; i >= 0; i-- {
		if err := cudaRemoveEntry(p.entries[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s cudaSlots) pinRef(ref cudaSlotRef) (*cudaPinnedSlot, error) {
	if ref.Name != "A" && ref.Name != "B" || !cudaValidRelease(ref.Release) {
		return nil, errors.New("no verified CUDA slot is selected")
	}
	path := filepath.Join(s.Base, ref.Name)
	// Require the exact enumerated name, not aliases for A/B on Windows.
	if err := cudaExactSlotName(path); err != nil {
		return nil, err
	}
	return s.pin(path, ref.Release)
}

func cudaExactSlotName(path string) error {
	p, err := cudaSlotNativePath(path)
	if err != nil {
		return err
	}
	var data syscall.Win32finddata
	h, err := syscall.FindFirstFile(p, &data)
	if err != nil {
		return err
	}
	defer syscall.FindClose(h)
	if syscall.UTF16ToString(data.FileName[:]) != filepath.Base(path) {
		return errors.New("CUDA path casing or alias does not match the exact slot")
	}
	return nil
}

func (s cudaSlots) Install() error {
	if s.Prepare == nil {
		return errors.New("reviewed CUDA stage preparer is missing")
	}
	return s.operate(true, func(state cudaSlotState, _ *os.File) error {
		name := "A"
		if state.Active.Name != "" {
			active, err := s.pinRef(state.Active)
			if err != nil {
				return fmt.Errorf("verify current CUDA slot before installing: %w", err)
			}
			defer active.close()
			if state.Active.Name == "A" {
				name = "B"
			}
		}
		target := filepath.Join(s.Base, name)
		var prior *cudaPinnedSlot
		if state.Previous.Name != "" {
			var err error
			prior, err = s.pinRef(state.Previous)
			if err != nil {
				return fmt.Errorf("verify owned inactive CUDA slot: %w", err)
			}
			defer prior.close()
		} else if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			return errors.New("inactive CUDA target is not vacant and is not an owned recorded slot")
		}
		stage, err := privateStage(s.Base)
		if err != nil {
			return err
		}
		defer os.Remove(stage) // failed partial/extraneous stages are not recursively removed
		_, closeStage, err := guarded(stage, true)
		if err != nil {
			return err
		}
		defer closeStage()
		for _, path := range []string{target, stage} {
			if err := checkBundleLength(path); err != nil {
				return err
			}
			if s.Preflight != nil {
				if err := s.Preflight(path); err != nil {
					return err
				}
			}
		}
		if err := s.Prepare(stage); err != nil {
			return err
		}
		checked, err := s.pin(stage, s.Release)
		if err != nil {
			return err
		}
		defer checked.close()
		if prior != nil {
			// Detach only the inactive reference before reclaiming its exact
			// inventory. An interrupted reclaim never selects an incomplete slot.
			withoutPrior := cudaSlotState{Active: state.Active}
			if err := s.writeState(state, withoutPrior); err != nil {
				return err
			}
			state = withoutPrior
			if err := prior.remove(); err != nil {
				return err
			}
		}
		checked.close()
		closeStage()
		if err := activateNew(stage, target); err != nil {
			return err
		}
		ref := cudaSlotRef{name, s.Release}
		final, err := s.pinRef(ref)
		if err != nil {
			return err // never publish an unverified destination
		}
		defer final.close()
		if err := s.writeState(state, cudaSlotState{ref, state.Active}); err != nil {
			return errors.Join(err, final.remove())
		}
		return nil
	})
}

func (s cudaSlots) Rollback() error {
	return s.operate(false, func(state cudaSlotState, _ *os.File) error {
		if state.Previous.Release != s.Release {
			return errors.New("rollback requires the reviewed installer matching the previous CUDA release")
		}
		destination, err := s.pinRef(state.Previous)
		if err != nil {
			return err
		}
		defer destination.close()
		return s.writeState(state, cudaSlotState{state.Previous, state.Active})
	})
}

func (s cudaSlots) Launch(start func(path string) error) error {
	if start == nil {
		return errors.New("CUDA starter is missing")
	}
	return s.operate(false, func(state cudaSlotState, lifetime *os.File) error {
		if state.Active.Release != s.Release {
			return errors.New("launch requires the reviewed installer matching the active CUDA release")
		}
		pinned, err := s.pinRef(state.Active)
		if err != nil {
			return err
		}
		defer pinned.close()
		// The detached starter must return after initiating the native normal
		// shell action, not wait for the child's process lifetime.
		if err := lifetime.Close(); err != nil {
			return err
		}
		return start(filepath.Join(s.Base, state.Active.Name, cudaSlotWorker))
	})
}

func (s cudaSlots) Uninstall() error {
	return s.operate(false, func(state cudaSlotState, _ *os.File) error {
		if state.Active.Release != s.Release {
			return errors.New("uninstall requires the reviewed installer matching the active CUDA release")
		}
		active, err := s.pinRef(state.Active)
		if err != nil {
			return err
		}
		defer active.close()
		if state.Previous.Name != "" {
			previous, err := s.pinRef(state.Previous)
			if err != nil {
				return err
			}
			defer previous.close()
			withoutPrior := cudaSlotState{Active: state.Active}
			if err := s.writeState(state, withoutPrior); err != nil {
				return err
			}
			state = withoutPrior
			if err := previous.remove(); err != nil {
				return err
			}
		}
		path := filepath.Join(s.Base, cudaSlotRecord)
		f, info, err := cudaSlotOpen(path, false, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 160))
		if err != nil || string(b) != encodeCudaSlots(state) {
			return errors.New("CUDA active record changed during uninstall")
		}
		// First remove selection, so an interrupted uninstall never launches a
		// partly removed slot. The base, both locks, and account stay untouched.
		if err := cudaRemoveEntry(cudaPinnedEntry{path, f, info, false}); err != nil {
			return err
		}
		return active.remove()
	})
}
