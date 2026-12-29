//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/abexamir/jjv/internal/jjvconf"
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

// isDaemon reports whether pid is a tunnel started with our run config.
func isDaemon(pid int) bool {
	var cmdline string
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		cmdline = string(b)
	} else {
		out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return false
		}
		cmdline = string(out)
	}
	return strings.Contains(cmdline, jjvconf.RunConfFile)
}
