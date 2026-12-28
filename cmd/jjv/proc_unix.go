//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// detach starts the daemon in its own session so it outlives the launching CLI.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// terminate asks the daemon to shut down (it closes xray and removes its pidfile).
func terminate(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}

// processAlive reports whether pid exists (signal 0 performs the check without signalling).
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}