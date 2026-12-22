//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

const cudaZoneSuffix = ":Zone.Identifier"
const cudaInternetZone = "[ZoneTransfer]\r\nZoneId=3\r\n"
const cudaZoneBound = 16 << 10

// Known folder, not an arbitrary app-controlled target. Keep the CUDA profile
// independent of the CPU installation and require the normal desktop token.
func cudaKnownLocalBase() (string, error) {
	if err := gpuSetupRequireStandardToken(); err != nil {
		return "", err
	}
	_, system, err := systemPaths()
	if err != nil {
		return "", err
	}
	var winFolder *syscall.Proc
	if err := gpuLoadDLL(system, "shell32.dll", map[string]**syscall.Proc{"SHGetFolderPathW": &winFolder}); err != nil {
		return "", err
	}
	var buf [260]uint16
	status, _, _ := winFolder.Call(0, 0x1c /* CSIDL_LOCAL_APPDATA */, 0, 0, uintptr(unsafe.Pointer(&buf[0])))
	base := syscall.UTF16ToString(buf[:])
	if status != 0 || !filepath.IsAbs(base) || filepath.Clean(base) != base || os.Getenv("LOCALAPPDATA") == "" || !strings.EqualFold(filepath.Clean(os.Getenv("LOCALAPPDATA")), base) {
		return "", errors.New("无法确认当前 Windows 用户的 Local AppData。")
	}
	return base, nil
}

func cudaOriginVolume(path string) error {
	// Also require named streams; a source that cannot report its existing
	// origin classification is not a sanctioned source for this installer.
	if err := localACLVolume(path); err != nil {
		return err
	}
	root := filepath.VolumeName(path) + `\`
	ptr := gpuWide(root)
	var flags uint32
	ok, _, e := k32.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(ptr)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, 0)
	if ok == 0 {
		return e
	}
	if flags&0x40000 == 0 {
		return errors.New("Windows 来源标记要求本机卷支持命名数据流。")
	}
	return nil
}

func cudaParseOrigin(raw []byte) (int, error) {
	if len(raw) == 0 || len(raw) > cudaZoneBound || bytes.ContainsRune(raw, 0) {
		return 0, errors.New("无效的 Windows 来源标记。")
	}
	section, found, zone := false, false, 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.EqualFold(line, "[ZoneTransfer]")
			continue
		}
		key, value, present := strings.Cut(line, "=")
		if section && present && strings.EqualFold(strings.TrimSpace(key), "ZoneId") {
			value = strings.TrimSpace(value)
			if found || len(value) != 1 || value[0] < '0' || value[0] > '4' {
				return 0, errors.New("无效的 Windows 来源级别。")
			}
			found, zone = true, int(value[0]-'0')
		}
	}
	if !found {
		return 0, errors.New("无法确定 Windows 文件来源级别。")
	}
	return zone, nil
}

func cudaReadOuterOrigin(outer string) ([]byte, func(), error) {
	if err := cudaOriginVolume(outer); err != nil {
		return nil, nil, err
	}
	_, release, err := guarded(outer, false)
	if err != nil {
		return nil, nil, err
	}
	p := gpuWide(`\\?\` + outer + cudaZoneSuffix)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil, release, nil
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	f := os.NewFile(uintptr(h), outer+cudaZoneSuffix)
	b, err := io.ReadAll(io.LimitReader(f, cudaZoneBound+1))
	err = errors.Join(err, f.Close())
	if err == nil {
		_, err = cudaParseOrigin(b)
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return b, release, nil
}

func cudaWriteOrigin(file string, zone []byte) error {
	if len(zone) == 0 {
		return nil
	}
	if _, err := cudaParseOrigin(zone); err != nil {
		return err
	}
	_, release, err := guarded(file, false)
	if err != nil {
		return err
	}
	defer release()
	p := gpuWide(`\\?\` + file + cudaZoneSuffix)
	h, err := syscall.CreateFile(p, syscall.GENERIC_WRITE, 0, nil, syscall.CREATE_NEW, 0, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), file+cudaZoneSuffix)
	n, err := f.Write(zone)
	if err == nil && n != len(zone) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func cudaMarkPreparedMedia(root string, embeddedZone []byte) error {
	internet := []byte(cudaInternetZone)
	if len(embeddedZone) != 0 {
		zone, err := cudaParseOrigin(embeddedZone)
		if err != nil {
			return err
		}
		if zone >= 3 {
			internet = embeddedZone
		}
	}
	var visited int
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		visited++
		if err != nil || visited > 4096 {
			return errors.New("无法完整标记 CUDA 媒体来源。")
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !safeRelative(filepath.ToSlash(rel)) {
			return errors.New("无法验证媒体文件路径。")
		}
		zone := embeddedZone
		if strings.HasPrefix(filepath.ToSlash(rel), "python/") {
			zone = internet
		}
		return cudaWriteOrigin(path, zone)
	})
}

func (b *cudaSingleBundle) stage(stage string, outerZone []byte, buildMedia func(string, func(string) error) error) error {
	if err := checkBundleLength(stage); err != nil {
		return err
	}
	if err := cudaOriginVolume(stage); err != nil {
		return err
	}
	names := make([]string, 0, len(b.files))
	for name := range b.files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !safeRelative(name) {
			return errCUDASingleBundle
		}
		body := b.files[name]
		path := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := writeExact(path, bytes.NewReader(body), int64(len(body))); err != nil {
			return err
		}
		if err := cudaWriteOrigin(path, outerZone); err != nil {
			return err
		}
	}
	// Preflight and staged provenance are both checked before the first download.
	// Only the bundled GUI Install callback can reach this fixed invocation.
	if err := buildMedia(stage, func(root string) error { return cudaMarkPreparedMedia(root, outerZone) }); err != nil {
		return err
	}
	seed := filepath.Join(stage, "media-kit")
	if err := checkTree(seed, nameSet(append(append([]string{}, seedInventory...), manifestName))); err != nil {
		return err
	}
	return os.RemoveAll(seed) // entire tree just generated in this private stage
}

func (b *cudaSingleBundle) verifySlot(root, release string) error {
	if release != b.release {
		return errors.New("该槽位需要与其版本匹配的已审核安装器。")
	}
	if err := cudaOriginVolume(root); err != nil {
		return err
	}
	names := make([]string, 0, len(b.active))
	for name := range b.active {
		names = append(names, name)
	}
	sort.Strings(names)
	if err := checkTree(root, nameSet(names)); err != nil {
		return fmt.Errorf("核对完整槽位内容：%w", err)
	}
	var total int64
	for _, name := range names {
		if err := func() error {
			f, done, err := guarded(filepath.Join(root, filepath.FromSlash(name)), false)
			if err != nil {
				return err
			}
			defer done()
			info, err := f.Stat()
			if err != nil || info.Size() < 0 || info.Size() > 100<<20 || info.Size() > (340<<20)-total {
				return errCUDASingleBundle
			}
			total += info.Size()
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
			if err != nil || n != info.Size() || fmt.Sprintf("%x", h.Sum(nil)) != b.active[name] {
				return errCUDASingleBundle
			}
			return nil
		}(); err != nil {
			return err
		}
	}
	return nil
}

func cudaCheckLaunchOrigin(path string, outerZone []byte) error {
	if filepath.Base(path) != cudaOuterApp || !filepath.IsAbs(path) {
		return errCUDASingleBundle
	}
	outerMin := 0
	if len(outerZone) != 0 {
		var err error
		outerMin, err = cudaParseOrigin(outerZone)
		if err != nil {
			return err
		}
	}
	type originItem struct {
		name     string
		required int
	}
	items := []originItem{
		{cudaOuterApp, outerMin}, {"local-media/aetherhub-media.exe", outerMin},
		{"local-media/renderer/avatar.exe", outerMin}, {"local-media/voice/aetherhub-system-voice.exe", outerMin},
		{"local-media/python/python.exe", max(3, outerMin)},
	}
	if cudaNestedVoiceExecutable != "" {
		items = append(items, originItem{cudaNestedVoiceExecutable, outerMin})
	}
	for _, item := range items {
		onDisk := filepath.Join(filepath.Dir(path), filepath.FromSlash(item.name))
		body, release, err := cudaReadOuterOrigin(onDisk)
		if err != nil {
			return err
		}
		release()
		if len(body) == 0 && item.required == 0 {
			continue
		}
		zone, err := cudaParseOrigin(body)
		if err != nil || zone < item.required {
			return errors.New("未能验证安装程序的 Windows 来源标记；不会尝试打开应用。")
		}
	}
	return nil
}

func cudaShellOpen(path string) error {
	outer, err := os.Executable()
	if err != nil {
		return err
	}
	outerZone, closeOuter, err := cudaReadOuterOrigin(outer)
	if err != nil {
		return err
	}
	defer closeOuter()
	if err := cudaCheckLaunchOrigin(path, outerZone); err != nil {
		return err
	}
	_, system, err := systemPaths()
	if err != nil {
		return err
	}
	var open *syscall.Proc
	if err := gpuLoadDLL(system, "shell32.dll", map[string]**syscall.Proc{"ShellExecuteW": &open}); err != nil {
		return err
	}
	verb, exe, dir := gpuWide("open"), gpuWide(path), gpuWide(system)
	// Normal OS open honors origin/trust restrictions. Never call runas,
	// pass arguments, use a shell command, or bypass a blocked launch.
	r, _, _ := open.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(exe)), 0, uintptr(unsafe.Pointer(dir)), 1)
	runtime.KeepAlive(verb)
	runtime.KeepAlive(exe)
	runtime.KeepAlive(dir)
	if r <= 32 {
		return errors.New("Windows 未确认打开程序；请遵守系统提示，不要绕过。")
	}
	return nil
}

func setupEntry() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, e := gpuLoadWin()
	if e != nil {
		os.Exit(2)
	}
	if len(os.Args) != 1 {
		a.showErrorWithTitle(errCUDASingleBundle, cudaErrorTitle)
		os.Exit(2)
	}
	bundle, e := loadCUDASingleBundle(cudaSingleEmbedded)
	if e != nil {
		a.showErrorWithTitle(e, cudaErrorTitle)
		os.Exit(2)
	}
	makeSlots := func() (cudaSlots, error) {
		base, e := cudaKnownLocalBase()
		if e != nil {
			return cudaSlots{}, e
		}
		return cudaSlots{Base: filepath.Join(base, "AetherHub", cudaInstallDir), Release: bundle.release, Verify: bundle.verifySlot,
			Prepare: func(stage string) error {
				outer, err := os.Executable()
				if err != nil {
					return err
				}
				zone, release, err := cudaReadOuterOrigin(outer)
				if err != nil {
					return err
				}
				defer release()
				return bundle.stage(stage, zone, func(stage string, mark func(string) error) error {
					return installWithOrigin(stage, options{download: true, accept: true}, io.Discard, mark)
				})
			}}, nil
	}
	invoke := func(action func(cudaSlots) error) func() error {
		return func() error {
			slots, err := makeSlots()
			if err != nil {
				return err
			}
			return action(slots)
		}
	}
	if err := runCUDASingleUI(a, cudaSingleUI{Review: bundle.reviewText(),
		Install:   invoke(func(s cudaSlots) error { return s.Install() }),
		Rollback:  invoke(func(s cudaSlots) error { return s.Rollback() }),
		Uninstall: invoke(func(s cudaSlots) error { return s.Uninstall() }),
		Launch:    invoke(func(s cudaSlots) error { return s.Launch(cudaShellOpen) }),
	}); err != nil {
		a.showErrorWithTitle(err, cudaErrorTitle)
		os.Exit(2)
	}
}
