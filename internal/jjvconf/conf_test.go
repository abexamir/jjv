package jjvconf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	old := SettingsFile
	defer func() { SettingsFile = old }()
	SettingsFile = filepath.Join(t.TempDir(), "config.json")

	if s, err := LoadSettings(); err != nil || s.Port != 1080 || s.Default != "proxy" {
		t.Fatalf("missing file: %+v, %v", s, err)
	}
	os.WriteFile(SettingsFile, []byte(`{"port":9,"rules":null}`), 0o600)
	if s, err := LoadSettings(); err != nil || s.Port != 9 || s.Listen != "127.0.0.1" || s.Rules == nil {
		t.Fatalf("partial file: %+v, %v", s, err)
	}
	os.WriteFile(SettingsFile, []byte(`{"port":`), 0o600)
	if _, err := LoadSettings(); err == nil {
		t.Fatal("corrupt file accepted")
	}
}
