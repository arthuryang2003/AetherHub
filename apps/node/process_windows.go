package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	createJob       = kernel32.NewProc("CreateJobObjectW")
	setJob          = kernel32.NewProc("SetInformationJobObject")
	getJob          = kernel32.NewProc("QueryInformationJobObject")
	assignJob       = kernel32.NewProc("AssignProcessToJobObject")
	termJob         = kernel32.NewProc("TerminateJobObject")
	snapshotThreads = kernel32.NewProc("CreateToolhelp32Snapshot")
	threadFirst     = kernel32.NewProc("Thread32First")
	threadNext      = kernel32.NewProc("Thread32Next")
	openThread      = kernel32.NewProc("OpenThread")
	resumeThread    = kernel32.NewProc("ResumeThread")
)

type jobBasicLimit struct {
	procTime, jobTime      int64
	flags                  uint32
	minWorking, maxWorking uintptr
	activeLimit            uint32
	affinity               uintptr
	priority, schedule     uint32
}
type jobExtendedLimit struct {
	b      jobBasicLimit
	io     [6]uint64
	limits [4]uintptr
}
type jobAccounting struct {
	time                                 [4]int64
	pageFault, total, active, terminated uint32
}
type threadEntry struct {
	size, usage, tid, pid uint32
	base, delta           int32
	flags                 uint32
}
type processBoundary struct{ handle syscall.Handle }

func newProcessBoundary(cmd *exec.Cmd) (*processBoundary, error) {
	h, _, _ := createJob.Call(0, 0)
	if h == 0 {
		return nil, errMedia
	}
	p := &processBoundary{handle: syscall.Handle(h)}
	b := jobExtendedLimit{}
	b.b.flags = 0x2000 // KILL_ON_JOB_CLOSE; no breakaway.
	if r, _, _ := setJob.Call(h, 9, uintptr(unsafe.Pointer(&b)), unsafe.Sizeof(b)); r == 0 {
		p.close()
		return nil, errMedia
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x4 | 0x08000000} // suspended; no console window
	return p, nil
}

func (p *processBoundary) attach(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return errMedia
	}
	pid := uint32(cmd.Process.Pid)
	ph, e := syscall.OpenProcess(0x0100|0x0001, false, pid) // SET_QUOTA + TERMINATE
	if e != nil {
		return errMedia
	}
	defer syscall.CloseHandle(ph)
	if r, _, _ := assignJob.Call(uintptr(p.handle), uintptr(ph)); r == 0 {
		return errMedia
	}
	snap, _, _ := snapshotThreads.Call(0x4, 0)
	if snap == 0 || snap == ^uintptr(0) {
		return errMedia
	}
	defer syscall.CloseHandle(syscall.Handle(snap))
	x := threadEntry{size: uint32(unsafe.Sizeof(threadEntry{}))}
	var tid uint32
	hit, _, _ := threadFirst.Call(snap, uintptr(unsafe.Pointer(&x)))
	for hit != 0 {
		if x.pid == pid {
			if tid != 0 {
				return errMedia
			}
			tid = x.tid
		}
		x.size = uint32(unsafe.Sizeof(x))
		hit, _, _ = threadNext.Call(snap, uintptr(unsafe.Pointer(&x)))
	}
	if tid == 0 {
		return errMedia
	}
	th, _, _ := openThread.Call(0x2, 0, uintptr(tid))
	if th == 0 {
		return errMedia
	}
	defer syscall.CloseHandle(syscall.Handle(th))
	if r, _, _ := resumeThread.Call(th); r != 1 {
		return errMedia
	}
	return nil
}
func (p *processBoundary) kill() {
	if p.handle != 0 {
		termJob.Call(uintptr(p.handle), 1)
	}
}
func (p *processBoundary) empty() bool {
	if p.handle == 0 {
		return false
	}
	a := jobAccounting{}
	ret, _, _ := getJob.Call(uintptr(p.handle), 1, uintptr(unsafe.Pointer(&a)), unsafe.Sizeof(a), 0)
	return ret != 0 && a.active == 0
}
func (p *processBoundary) close() {
	if p.handle != 0 {
		_ = syscall.CloseHandle(p.handle)
		p.handle = 0
	}
}
