package main

import (
	"errors"
	"fmt"
	"os"
)

// cmdAutostart makes `jjv up` run at login, for the current user only.
func cmdAutostart(args []string) error {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return errors.New("usage: jjv autostart on|off")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := setAutostart(args[0] == "on", exe); err != nil {
		return err
	}
	fmt.Printf("autostart %s\n", args[0])
	return nil
}
