package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// cmdBootstrap captures the API endpoints and device id from the installed macOS app. Other
// machines get theirs from a bundle. An existing device identity is kept, only refreshed.
func cmdBootstrap(_ []string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("bootstrap reads the macOS app; on other systems use `jjv bundle import`")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	const app = "app.jumpjumpvpn.jumpjumpvpn"
	prefs := filepath.Join(home, "Library/Containers", app, "Data/Library/Preferences", app+".plist")
	pref := func(key string) string {
		return output("plutil", "-extract", `flutter\.`+key, "raw", "-o", "-", prefs)
	}
	id, rawAPI := pref("deviceId"), pref("apiGroupConfig")
	var api map[string]any
	if id == "" || json.Unmarshal([]byte(rawAPI), &api) != nil || api == nil {
		return errors.New("the app's data is not available; open the JumpJump app once and make sure " +
			"your terminal may read it (Privacy & Security), or use `jjv bundle import`")
	}
	dev, err := jjvconf.LoadDevice()
	if errors.Is(err, os.ErrNotExist) {
		dev, err = newDevice()
	}
	if err != nil {
		return err
	}
	dev["deviceId"] = id
	if v, err := strconv.Atoi(pref("appVersionNew")); err == nil {
		dev["appVer"] = v
	}
	if dev["appVer"] == nil {
		return errors.New("the app's version is not available; open the JumpJump app once")
	}
	api["deviceId"] = id
	if err := jjvconf.SaveDevice(dev); err != nil {
		return err
	}
	if err := jjvconf.WritePrivate(jjvconf.ApiConfFile, api); err != nil {
		return err
	}
	fmt.Println("captured the device identity and API endpoints; now run `jjv login`")
	return nil
}

// newDevice describes this Mac. The server keys on deviceId, so the fingerprint only has to
// be stable, not real.
func newDevice() (jjvconf.Device, error) {
	fp := make([]byte, 16)
	if _, err := rand.Read(fp); err != nil {
		return nil, err
	}
	lang, region := "en", "US"
	locale, _, _ := strings.Cut(output("defaults", "read", "-g", "AppleLocale"), "@")
	if l, r, ok := strings.Cut(locale, "_"); ok {
		lang, region = l, r
	}
	zone := "UTC"
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, z, ok := strings.Cut(p, "zoneinfo/"); ok {
			zone = z
		}
	}
	_, offset := time.Now().Zone()
	return jjvconf.Device{
		"productId": 10001, "platform": jjvconf.PlatformTag, "channel": jjvconf.ChannelTag,
		"lang": lang, "deviceModel": output("sysctl", "-n", "hw.model"),
		"deviceOs": fmt.Sprintf("Version %s (Build %s)",
			output("sw_vers", "-productVersion"), output("sw_vers", "-buildVersion")),
		"deviceInfoV2": map[string]any{"countryCode": region, "languageCode": lang,
			"timezone": fmt.Sprintf("UTC%+d", offset/3600), "timezoneCountry": zone},
		"fingerprintRawDatas": map[string]any{"keychain": hex.EncodeToString(fp),
			"googleID": "", "gsfID": "", "mediaID": "", "androidID": ""},
		"routerUserGeo": map[string]any{}, "useOtherVpn": false,
	}, nil
}

func output(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
