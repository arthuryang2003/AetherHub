//go:build windows && amd64 && aetherhub_cuda_review_components

// Private Windows/amd64 procedural renderer using the installed NVIDIA Driver API.
package main

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

//go:embed avatar-sm86.cubin
var moduleImage []byte

const (
	width                     = 320
	height                    = 180
	block                     = 128
	audioBytes                = 3200
	frameBytes                = width * height * 3
	paletteBytes              = 44
	loadLibrarySearchSystem32 = 0x800
)

type driver struct {
	dll                                                   syscall.Handle
	context, module, devicePCM, deviceFeatures, deviceRGB uintptr
	featuresKernel, renderKernel                          uintptr
	procs                                                 map[string]*syscall.Proc
}

func status(op string, result uintptr) error {
	if int32(result) != 0 {
		return fmt.Errorf("%s returned CUDA status %d", op, int32(result))
	}
	return nil
}

func connect() (*driver, error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll") // Windows KnownDLL
	load := kernel32.NewProc("LoadLibraryExW")
	name, _ := syscall.UTF16PtrFromString("nvcuda.dll")
	h, _, err := load.Call(uintptr(unsafe.Pointer(name)), 0, loadLibrarySearchSystem32)
	if h == 0 {
		return nil, fmt.Errorf("installed NVIDIA Driver API unavailable: %w", err)
	}
	d := &driver{dll: syscall.Handle(h), procs: map[string]*syscall.Proc{}}
	library := &syscall.DLL{Name: "nvcuda.dll", Handle: d.dll}
	for _, name := range []string{
		"cuInit", "cuDeviceGet", "cuDeviceGetAttribute", "cuCtxCreate_v2", "cuCtxDestroy_v2", "cuCtxSynchronize",
		"cuModuleLoadData", "cuModuleGetFunction", "cuModuleUnload", "cuMemAlloc_v2", "cuMemFree_v2",
		"cuMemcpyHtoD_v2", "cuMemcpyDtoH_v2", "cuLaunchKernel",
	} {
		p, err := library.FindProc(name)
		if err != nil {
			_ = syscall.FreeLibrary(d.dll)
			return nil, err
		}
		d.procs[name] = p
	}
	return d, nil
}

func (d *driver) initialize() error {
	r, _, _ := d.procs["cuInit"].Call(0)
	if err := status("cuInit", r); err != nil {
		return err
	}
	var device int32
	r, _, _ = d.procs["cuDeviceGet"].Call(uintptr(unsafe.Pointer(&device)), 0)
	if err := status("cuDeviceGet", r); err != nil {
		return err
	}
	var major, minor int32
	// CU_DEVICE_ATTRIBUTE_COMPUTE_CAPABILITY_MAJOR / MINOR from CUDA 11.7.
	r, _, _ = d.procs["cuDeviceGetAttribute"].Call(uintptr(unsafe.Pointer(&major)), 75, uintptr(device))
	if err := status("compute capability major", r); err != nil {
		return err
	}
	r, _, _ = d.procs["cuDeviceGetAttribute"].Call(uintptr(unsafe.Pointer(&minor)), 76, uintptr(device))
	if err := status("compute capability minor", r); err != nil {
		return err
	}
	if major != 8 || minor != 6 {
		return fmt.Errorf("CUDA sm_86 is required, got compute capability %d.%d", major, minor)
	}
	r, _, _ = d.procs["cuCtxCreate_v2"].Call(uintptr(unsafe.Pointer(&d.context)), 0, uintptr(device))
	if err := status("cuCtxCreate_v2", r); err != nil {
		return err
	}
	r, _, _ = d.procs["cuModuleLoadData"].Call(uintptr(unsafe.Pointer(&d.module)), uintptr(unsafe.Pointer(&moduleImage[0])))
	runtime.KeepAlive(moduleImage)
	if err := status("cuModuleLoadData(sm_86)", r); err != nil {
		return err
	}
	for _, kernel := range []struct {
		name string
		dst  *uintptr
	}{{"features", &d.featuresKernel}, {"render", &d.renderKernel}} {
		name, _ := syscall.BytePtrFromString(kernel.name)
		r, _, _ = d.procs["cuModuleGetFunction"].Call(uintptr(unsafe.Pointer(kernel.dst)), d.module, uintptr(unsafe.Pointer(name)))
		if err := status("cuModuleGetFunction("+kernel.name+")", r); err != nil {
			return err
		}
	}
	for _, buffer := range []struct {
		dst *uintptr
		n   uintptr
	}{{&d.devicePCM, audioBytes}, {&d.deviceFeatures, 8}, {&d.deviceRGB, frameBytes}} {
		r, _, _ = d.procs["cuMemAlloc_v2"].Call(uintptr(unsafe.Pointer(buffer.dst)), buffer.n)
		if err := status("cuMemAlloc_v2", r); err != nil {
			return err
		}
	}
	return nil
}

func (d *driver) close() (err error) {
	for _, p := range []uintptr{d.deviceRGB, d.deviceFeatures, d.devicePCM} {
		if p != 0 {
			r, _, _ := d.procs["cuMemFree_v2"].Call(p)
			err = errors.Join(err, status("cuMemFree_v2", r))
		}
	}
	if d.module != 0 {
		r, _, _ := d.procs["cuModuleUnload"].Call(d.module)
		err = errors.Join(err, status("cuModuleUnload", r))
	}
	if d.context != 0 {
		r, _, _ := d.procs["cuCtxDestroy_v2"].Call(d.context)
		err = errors.Join(err, status("cuCtxDestroy_v2", r))
	}
	return errors.Join(err, syscall.FreeLibrary(d.dll))
}

func (d *driver) launch(kernel, grid uintptr, args []byte) error {
	// cuLaunchKernel's packed arguments are copied during this synchronous host call.
	// Pin Go storage whose address is carried indirectly in the Driver API extra array.
	size := uintptr(len(args))
	var pin runtime.Pinner
	pin.Pin(&args[0])
	pin.Pin(&size)
	defer pin.Unpin()
	extra := [...]uintptr{1, uintptr(unsafe.Pointer(&args[0])), 2, uintptr(unsafe.Pointer(&size)), 0}
	r, _, _ := d.procs["cuLaunchKernel"].Call(kernel, grid, 1, 1, block, 1, 1, 0, 0, 0, uintptr(unsafe.Pointer(&extra[0])))
	runtime.KeepAlive(args)
	return status("cuLaunchKernel", r)
}

func run(session bool) (retErr error) {
	var palette [paletteBytes]byte
	if _, err := io.ReadFull(os.Stdin, palette[:]); err != nil {
		return err
	}
	for offset := 0; offset < len(palette); offset += 4 {
		if binary.LittleEndian.Uint32(palette[offset:]) > 0xffffff {
			return errors.New("invalid procedural palette")
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	d, err := connect()
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.close()) }()
	if err := d.initialize(); err != nil {
		return err
	}
	if _, err := os.Stdout.Write([]byte{'R'}); err != nil {
		return err
	}
	var pcm [audioBytes]byte
	var rgb [frameBytes]byte
	var features [16]byte
	var render [64]byte
	binary.LittleEndian.PutUint64(features[:8], uint64(d.devicePCM))
	binary.LittleEndian.PutUint64(features[8:], uint64(d.deviceFeatures))
	binary.LittleEndian.PutUint64(render[:8], uint64(d.deviceRGB))
	binary.LittleEndian.PutUint64(render[8:16], uint64(d.deviceFeatures))
	copy(render[16:60], palette[:])
	for frame := uint32(0); ; frame++ {
		_, err := io.ReadFull(os.Stdin, pcm[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !session && frame >= 300 {
			return errors.New("standalone frame bound exceeded")
		}
		r, _, _ := d.procs["cuMemcpyHtoD_v2"].Call(d.devicePCM, uintptr(unsafe.Pointer(&pcm[0])), audioBytes)
		if err := status("copy PCM to GPU", r); err != nil {
			return err
		}
		if err := d.launch(d.featuresKernel, 1, features[:]); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(render[60:], frame)
		if err := d.launch(d.renderKernel, (width*height+block-1)/block, render[:]); err != nil {
			return err
		}
		r, _, _ = d.procs["cuCtxSynchronize"].Call()
		if err := status("synchronize GPU frame", r); err != nil {
			return err
		}
		r, _, _ = d.procs["cuMemcpyDtoH_v2"].Call(uintptr(unsafe.Pointer(&rgb[0])), d.deviceRGB, frameBytes)
		if err := status("copy GPU frame", r); err != nil {
			return err
		}
		if _, err := os.Stdout.Write(rgb[:]); err != nil {
			return err
		}
	}
}

func main() {
	session := len(os.Args) == 2 && os.Args[1] == "--node-session"
	if len(os.Args) != 1 && !session {
		os.Exit(3)
	}
	if err := run(session); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}
