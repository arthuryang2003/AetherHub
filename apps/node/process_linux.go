package main

import (
	"errors"
	"os/exec"
	"syscall"
)

type processBoundary struct{ pgid int }

func newProcessBoundary(cmd *exec.Cmd) (*processBoundary, error) {
	// The driver and every process it creates stay in this group. Parent-death
	// TERM lets its own IPC/runner watchdog clean up after a Node crash.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	return &processBoundary{}, nil
}
func (p *processBoundary) attach(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return errMedia
	}
	p.pgid = cmd.Process.Pid
	return nil
}
func (p *processBoundary) kill() {
	if p.pgid > 0 {
		_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
	}
}
func (p *processBoundary) empty() bool {
	return p.pgid > 0 && errors.Is(syscall.Kill(-p.pgid, 0), syscall.ESRCH)
}
func (p *processBoundary) close() {
	if !p.empty() {
		p.kill()
	}
}
