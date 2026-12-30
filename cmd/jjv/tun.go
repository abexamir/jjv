package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/abexamir/jjv/internal/dataplane"
	"github.com/abexamir/jjv/internal/jjvapi"
	"github.com/abexamir/jjv/internal/jjvconf"
)

// cmdMode shows or changes how traffic reaches the tunnel.
func cmdMode(args []string) error {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		fmt.Println(describeMode(s))
		return nil
	}
	if len(args) != 1 || (args[0] != jjvconf.ModeTun && args[0] != jjvconf.ModeProxy) {
		return errors.New("usage: jjv mode [proxy|tun]")
	}
	s.Mode = args[0]
	if s.Tun() && !dataplane.TunSupported {
		return errors.New("TUN mode is not available on this system yet")
	}
	if runningPid() > 0 {
		if err := startNode(s); err != nil {
			return err
		}
	} else if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	fmt.Println(describeMode(s))
	return nil
}

func describeMode(s jjvconf.Settings) string {
	if s.Tun() {
		return "mode: tun (the whole system uses the tunnel)"
	}
	return "mode: proxy (only programs pointed at the proxy use the tunnel)"
}

// authorize gets administrator rights if s needs them, before anything is changed.
func authorize(s jjvconf.Settings) error {
	if !s.Tun() || os.Geteuid() == 0 {
		return nil
	}
	if err := sudo("-v"); err != nil {
		return fmt.Errorf("TUN mode needs administrator rights: %w", err)
	}
	return nil
}

// launch starts the daemon and waits until it is ready. In TUN mode only the daemon runs as
// root; it stops when its run config is removed, so `jjv down` needs no password.
func launch(s jjvconf.Settings) error {
	if !s.Tun() || os.Geteuid() == 0 {
		return launchDaemon(s)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return sudo("--", "/usr/bin/env", "JJV_CONFIG="+jjvconf.ConfDir, "JJV_STATE="+jjvconf.StateDir,
		"JJV_SHARE="+jjvconf.ShareDir, "JJV_ASSETS="+jjvconf.AssetsDir, exe, "__launch")
}

// cmdLaunch is the privileged half of launch.
func cmdLaunch(_ []string) error {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	return launchDaemon(s)
}

func sudo(args ...string) error {
	cmd := exec.Command("sudo", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// tunUp reports whether the whole system currently goes through the tunnel.
func tunUp() bool {
	s, err := jjvconf.LoadSettings()
	return err == nil && s.Tun() && runningPid() > 0
}

// bypassTun keeps this process's API calls and server tests out of a running TUN, so that they
// measure the real network and still work when the tunnel does not.
func bypassTun() error {
	if !tunUp() {
		return nil
	}
	name, err := dataplane.PhysicalInterface()
	if err != nil {
		return err
	}
	control, err := dataplane.BindControl(name)
	if err != nil {
		return err
	}
	jjvapi.SetDialControl(control)
	dataplane.ProbeInterface = name
	return nil
}
