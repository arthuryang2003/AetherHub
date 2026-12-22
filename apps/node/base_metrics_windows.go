package main

import (
	"context"
	"fmt"
	"math/bits"
	"syscall"
	"time"
	"unsafe"
)

var (
	getSystemTimes = kernel32.NewProc("GetSystemTimes")
	getGroupCount  = kernel32.NewProc("GetActiveProcessorGroupCount")
	getMemory      = kernel32.NewProc("GlobalMemoryStatusEx")
)

type cpuTimes struct{ idle, kernel, user uint64 }

type memoryStatusEx struct {
	Length, Load                             uint32
	TotalPhysical, AvailablePhysical         uint64
	TotalPageFile, AvailablePageFile         uint64
	TotalVirtual, AvailableVirtual, Reserved uint64
}

func windowsCPUTime() (cpuTimes, bool) {
	// Windows restricts GetSystemTimes to the caller's primary group on
	// multi-group hosts. Do not mislabel a partial reading as machine-wide.
	if getGroupCount.Find() != nil || getSystemTimes.Find() != nil {
		return cpuTimes{}, false
	}
	count, _, _ := getGroupCount.Call()
	if count != 1 {
		return cpuTimes{}, false
	}
	var idle, kernel, user syscall.Filetime
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	toTicks := func(t syscall.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	return cpuTimes{toTicks(idle), toTicks(kernel), toTicks(user)}, ok != 0
}

func activeCPUPercent(before, after cpuTimes) (uint64, bool) {
	if after.idle < before.idle || after.kernel < before.kernel || after.user < before.user {
		return 0, false
	}
	idle := after.idle - before.idle
	kernel := after.kernel - before.kernel // includes idle
	total, overflow := bits.Add64(kernel, after.user-before.user, 0)
	if total == 0 || overflow != 0 || idle > kernel {
		return 0, false
	}
	// Exact integer percentage even if passed unusually large test counters.
	hi, lo := bits.Mul64(total-idle, 100)
	pct, _ := bits.Div64(hi, lo, total)
	return pct, true
}

func windowsPhysicalMemory() (available, total uint64, ok bool) {
	if getMemory.Find() != nil {
		return 0, 0, false
	}
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	ret, _, _ := getMemory.Call(uintptr(unsafe.Pointer(&m)))
	if ret == 0 || m.TotalPhysical < 1<<20 || m.AvailablePhysical > m.TotalPhysical {
		return 0, 0, false
	}
	return m.AvailablePhysical >> 20, m.TotalPhysical >> 20, true
}

// Called only by the explicit local-only GUI action. It gathers a one-time
// preview; nothing is saved or transmitted, and unsupported readings are omitted.
func guiLocalMeasurements(ctx context.Context) (string, error) {
	return localMeasurements(ctx, windowsCPUTime, windowsPhysicalMemory, 250*time.Millisecond)
}

func localMeasurements(ctx context.Context, cpu func() (cpuTimes, bool), memory func() (uint64, uint64, bool), interval time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cpuLine := "CPU: unavailable"
	before, ok := cpu()
	if ok {
		if !wait(ctx, interval) {
			return "", ctx.Err()
		}
		if after, ok := cpu(); ok {
			if p, valid := activeCPUPercent(before, after); valid {
				cpuLine = fmt.Sprintf("CPU: %d%%", p)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	a, t, ok := memory()
	if ok && t > 0 && a <= t {
		return fmt.Sprintf("%s\nRAM available: %d MiB\nRAM total: %d MiB", cpuLine, a, t), nil
	}
	return cpuLine + "\nRAM available: unavailable\nRAM total: unavailable", nil
}
