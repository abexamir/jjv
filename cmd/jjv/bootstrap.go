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

// cmdBootstrap sets up this machine's device identity and API endpoints. On macOS it captures
// both from the installed app; everywhere else — or when the app's data is unavailable — it
// generates a fresh deviceId, which the server accepts and registers at first login, so no
// official client is required. An existing device identity is kept, only refreshed.
func cmdBootstrap(_ []string) error {
	// Best-effort: the installed macOS app carries a registered device id + the API endpoints.
	appID, rawAPI, appVer := "", "", ""
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		const app = "app.jumpjumpvpn.jumpjumpvpn"
		prefs := filepath.Join(home, "Library/Containers", app, "Data/Library/Preferences", app+".plist")
		pref := func(key string) string {
			return output("plutil", "-extract", `flutter\.`+key, "raw", "-o", "-", prefs)
		}
		appID, rawAPI, appVer = pref("deviceId"), pref("apiGroupConfig"), pref("appVersionNew")
	}

	// Device identity: keep an existing one, else the app's registered id, else generate a
	// fresh deviceId — the server registers a brand-new deviceId at login.
	dev, err := jjvconf.LoadDevice()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if dev == nil {
		if appID != "" {
			dev, err = newDevice()
		} else {
			dev, err = selfGeneratedDevice()
		}
		if err != nil {
			return err
		}
	}
	if appID != "" {
		dev["deviceId"] = appID
	}
	if v, err := strconv.Atoi(appVer); err == nil {
		dev["appVer"] = v
	} else if dev["appVer"] == nil {
		dev["appVer"] = appVerOrDefault()
	}
	if err := jjvconf.SaveDevice(dev); err != nil {
		return err
	}

	// API endpoints: from the app when present; otherwise keep an existing apiconfig.json.
	if rawAPI != "" {
		var api map[string]any
		if json.Unmarshal([]byte(rawAPI), &api) == nil && api != nil {
			api["deviceId"] = dev["deviceId"]
			if err := jjvconf.WritePrivate(jjvconf.ApiConfFile, api); err != nil {
				return err
			}
		}
	}

	if appID != "" {
		fmt.Println("captured the device identity and API endpoints from the app.")
	} else {
		fmt.Println("generated a fresh device identity — the server registers it on first login.")
	}
	if _, err := os.Stat(jjvconf.ApiConfFile); err != nil {
		fmt.Println("note: no API endpoints yet; run `jjv bundle import <file>` (or add apiconfig.json) before logging in.")
	}
	fmt.Println("now run `jjv login`")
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

// defaultAppVer is the app version a self-generated identity reports. The server version-gates
// (43004 when too old), so keep this near a current release; JJV_APP_VER overrides it.
const defaultAppVer = 365

// appVerOrDefault returns JJV_APP_VER when set and valid, else defaultAppVer.
func appVerOrDefault() int {
	if v := os.Getenv("JJV_APP_VER"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultAppVer
}

// selfGeneratedDevice builds a complete device identity from nothing: a random deviceId the
// server accepts and registers at first login, plus best-effort, OS-agnostic system info. The
// server keys devices on deviceId, so the descriptive fields only need to be plausible.
func selfGeneratedDevice() (jjvconf.Device, error) {
	idB := make([]byte, 16)
	if _, err := rand.Read(idB); err != nil {
		return nil, err
	}
	fpB := make([]byte, 16)
	if _, err := rand.Read(fpB); err != nil {
		return nil, err
	}
	lang, region := localeFromEnv()
	offset, zone := timezoneInfo()
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "jjv"
	}
	return jjvconf.Device{
		"productId": 10001, "platform": jjvconf.PlatformTag, "channel": jjvconf.ChannelTag,
		"appVer": appVerOrDefault(), "lang": lang, "deviceId": hex.EncodeToString(idB),
		"deviceModel": host, "deviceOs": deviceOSString(),
		"deviceInfoV2": map[string]any{"countryCode": region, "languageCode": lang,
			"timezone": fmt.Sprintf("UTC%+d", offset), "timezoneCountry": zone},
		"fingerprintRawDatas": map[string]any{"keychain": hex.EncodeToString(fpB),
			"googleID": "", "gsfID": "", "mediaID": "", "androidID": ""},
		"routerUserGeo": map[string]any{}, "useOtherVpn": false,
	}, nil
}

// localeFromEnv derives a language/region pair from LC_ALL/LANG, defaulting to en/US.
func localeFromEnv() (lang, region string) {
	lang, region = "en", "US"
	loc := os.Getenv("LC_ALL")
	if loc == "" {
		loc = os.Getenv("LANG")
	}
	if i := strings.IndexAny(loc, ".@"); i >= 0 {
		loc = loc[:i]
	}
	loc = strings.ReplaceAll(loc, "-", "_")
	parts := strings.Split(loc, "_")
	if len(parts[0]) == 2 && isAlpha(parts[0]) {
		lang = strings.ToLower(parts[0])
	}
	if len(parts) > 1 && len(parts[1]) == 2 && isAlpha(parts[1]) {
		region = strings.ToUpper(parts[1])
	}
	return
}

func isAlpha(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return false
		}
	}
	return true
}

// timezoneInfo returns the local UTC offset (hours) and an IANA-style zone name, best-effort.
func timezoneInfo() (int, string) {
	zone := "UTC"
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, z, ok := strings.Cut(p, "zoneinfo/"); ok {
			zone = z
		}
	}
	_, off := time.Now().Zone()
	return off / 3600, zone
}

// deviceOSString describes the operating system plausibly, per-platform, best-effort.
func deviceOSString() string {
	switch runtime.GOOS {
	case "darwin":
		if v := output("sw_vers", "-productVersion"); v != "" {
			return "Version " + v
		}
	case "linux":
		if b, err := os.ReadFile("/etc/os-release"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
				}
			}
		}
		if r := output("uname", "-r"); r != "" {
			return "Linux " + r
		}
	}
	return runtime.GOOS
}

func output(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
