package main

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

func setAutostart(on bool, exe string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if on {
		return k.SetStringValue("jjv", `"`+exe+`" up`)
	}
	if err := k.DeleteValue("jjv"); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
