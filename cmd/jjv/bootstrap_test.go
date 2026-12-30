package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abexamir/jjv/internal/jjvconf"
)

func TestEnsureDevice(t *testing.T) {
	old := jjvconf.DeviceFile
	defer func() { jjvconf.DeviceFile = old }()
	jjvconf.DeviceFile = filepath.Join(t.TempDir(), "device.json")

	if created, err := ensureDevice(); err != nil || !created {
		t.Fatalf("first run: %v, %v", created, err)
	}
	first, _ := os.ReadFile(jjvconf.DeviceFile)
	if created, err := ensureDevice(); err != nil || created {
		t.Fatalf("second run: %v, %v", created, err)
	}
	if again, _ := os.ReadFile(jjvconf.DeviceFile); string(again) != string(first) {
		t.Error("the existing identity changed")
	}
	dev, err := jjvconf.LoadDevice()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range jjvconf.PayloadFields {
		if _, ok := dev[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if id, _ := dev["deviceId"].(string); len(id) != 32 {
		t.Errorf("deviceId has %d characters", len(id))
	}
	if host, _ := os.Hostname(); len(host) > 3 && strings.Contains(string(first), host) {
		t.Error("the identity contains the hostname")
	}
	os.WriteFile(jjvconf.DeviceFile, []byte(`{`), 0o600)
	if _, err := ensureDevice(); err == nil {
		t.Error("a corrupt identity was replaced")
	}
}

func TestParseLocale(t *testing.T) {
	for in, want := range map[string]string{
		"de_DE.UTF-8": "de DE", "zh-Hans_CN": "zh CN", "en_US@rg=irzzzz": "en US",
		"C.UTF-8": "en US", "": "en US", "fr": "fr US",
	} {
		if l, r := parseLocale(in); l+" "+r != want {
			t.Errorf("%q: got %s %s", in, l, r)
		}
	}
}
