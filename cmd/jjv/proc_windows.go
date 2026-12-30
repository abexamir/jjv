//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	stillActive     = 259
	detachedProcess = 0x00000008
	createNoWindow  = 0x08000000
)

// detach starts the daemon without a console so it outlives the launching CLI.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNoWindow}
}

// terminate stops the daemon process.
func terminate(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGTERM) // Go maps this to TerminateProcess on Windows
}

// isDaemon reports whether pid is a live process running this executable.
func isDaemon(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return false
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return false
	}
	exe, err := os.Executable()
	image := windows.UTF16ToString(buf[:n])
	// `jjv update` moves a running binary to exe.old.
	return err == nil && (strings.EqualFold(image, exe) || strings.EqualFold(image, exe+".old"))
}
