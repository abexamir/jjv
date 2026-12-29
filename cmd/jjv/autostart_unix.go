//go:build !windows

package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// AbandonProcessGroup keeps launchd from killing the tunnel when `jjv up` returns.
const launchAgent = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>jjv</string>
<key>ProgramArguments</key><array><string>%s</string><string>up</string></array>
<key>RunAtLoad</key><true/>
<key>AbandonProcessGroup</key><true/>
</dict></plist>
`

const systemdUnit = `[Unit]
Description=jjv SOCKS5 proxy

[Service]
Type=oneshot
RemainAfterExit=yes
KillMode=process
ExecStart="%s" up
ExecStop="%s" down

[Install]
WantedBy=default.target
`

func setAutostart(on bool, exe string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		var esc bytes.Buffer
		if err := xml.EscapeText(&esc, []byte(exe)); err != nil {
			return err
		}
		return writeOrRemove(on, filepath.Join(home, "Library/LaunchAgents/jjv.plist"),
			fmt.Sprintf(launchAgent, esc.String()))
	}
	unit := filepath.Join(home, ".config/systemd/user/jjv.service")
	if !on {
		// Not --now: turning autostart off leaves a running tunnel up.
		_ = exec.Command("systemctl", "--user", "disable", "jjv.service").Run()
		return writeOrRemove(false, unit, "")
	}
	quoted := strings.ReplaceAll(exe, "%", "%%")
	if err := writeOrRemove(true, unit, fmt.Sprintf(systemdUnit, quoted, quoted)); err != nil {
		return err
	}
	if out, err := exec.Command("systemctl", "--user", "enable", "jjv.service").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeOrRemove(on bool, path, text string) error {
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}
