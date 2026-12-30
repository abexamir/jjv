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

func TestLoadApiConf(t *testing.T) {
	old := ApiConfFile
	defer func() { ApiConfFile = old }()
	ApiConfFile = filepath.Join(t.TempDir(), "apiconfig.json")

	c, err := LoadApiConf()
	if err != nil {
		t.Fatal(err)
	}
	builtin := len(c.FallbackApiGroupUrls["xapi"])
	if builtin == 0 || len(c.FallbackApiGroupUrls["xrouter"]) == 0 {
		t.Fatal("no built-in endpoints")
	}
	os.WriteFile(ApiConfFile, []byte(`{"apiGroupUrls":{"xapi":["http://a"]},"fallbackApiGroupUrls":null}`), 0o600)
	c, err = LoadApiConf()
	if err != nil || len(c.ApiGroupUrls["xapi"]) != 1 || len(c.FallbackApiGroupUrls["xapi"]) != builtin {
		t.Fatalf("override: %+v, %v", c, err)
	}
	os.WriteFile(ApiConfFile, []byte(`{`), 0o600)
	if _, err := LoadApiConf(); err == nil {
		t.Fatal("corrupt file accepted")
	}
}

func TestAppVer(t *testing.T) {
	t.Setenv("JJV_APP_VER", "")
	for _, c := range []struct {
		stored any
		want   int
	}{{nil, DefaultAppVer}, {float64(1), DefaultAppVer}, {float64(9999), 9999}} {
		if got := appVer(c.stored); got != c.want {
			t.Errorf("%v: got %d", c.stored, got)
		}
	}
	t.Setenv("JJV_APP_VER", "400")
	if got := appVer(float64(9999)); got != 400 {
		t.Errorf("override: got %d", got)
	}
}
