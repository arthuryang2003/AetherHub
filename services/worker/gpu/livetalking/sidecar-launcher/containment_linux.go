package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func configureContainment() error {
	pgid := syscall.Getpgrp()
	if pgid != os.Getpid() {
		return fmt.Errorf("sidecar must be the leader of its own Linux process group")
	}
	// Node uses Linux Pdeathsig=SIGTERM for its immediate launcher. Register
	// before creating Python; a signal before registration leaves no descendants.
	dead := make(chan os.Signal, 1)
	signal.Notify(dead, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-dead
		// Include self and descendants which inherit the group; no child opts
		// into a new session. No process outside this owned group can be signaled.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		os.Exit(2)
	}()
	return nil
}
