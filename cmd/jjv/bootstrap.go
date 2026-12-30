package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// cmdBootstrap prepares this machine for `jjv login`, which also does it when needed.
func cmdBootstrap(_ []string) error {
	created, err := ensureDevice()
	if err != nil {
		return err
	}
	if created {
		fmt.Println("generated a device identity; the server registers it on first login")
	} else {
		fmt.Println("keeping the existing device identity")
	}
	if err := ensureKeys(); err != nil {
		return err
	}
	fmt.Println("ready; now run `jjv login`")
	return nil
}

// ensureDevice generates a device identity unless one exists, and reports whether it did.
func ensureDevice() (bool, error) {
	dev, err := jjvconf.LoadDevice()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("%s is not usable: %w", jjvconf.DeviceFile, err)
	}
	if id, _ := dev["deviceId"].(string); id != "" {
		return false, nil
	}
	if dev, err = newDevice(); err != nil {
		return false, err
	}
	return true, jjvconf.SaveDevice(dev)
}

// ensureKeys asks for the API keys when they are missing and someone is there to answer.
func ensureKeys() error {
	_, err := jjvconf.LoadCrypto()
	if !errors.Is(err, jjvconf.ErrMissingKeys) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return err
	}
	fmt.Fprintln(os.Stderr, "The API keys are not set up yet. Paste them once (input is hidden).")
	var k jjvconf.CryptoKeys
	for _, f := range []struct {
		name string
		dst  *string
	}{{"req_key", &k.ReqKey}, {"resp_key", &k.RespKey}, {"crypto_key_hdr", &k.CryptoKeyHdr}} {
		v, err := readPasswordHidden(f.name + ": ")
		if err != nil {
			return err
		}
		*f.dst = strings.TrimSpace(v)
	}
	if !k.Valid() {
		return errors.New("those keys don't look right: req_key and resp_key have 32 characters, " +
			"and crypto_key_hdr can't be empty")
	}
	return jjvconf.WritePrivate(jjvconf.CryptoFile, k)
}

// newDevice makes a device identity. The server keys on the random deviceId, so the rest only
// has to be plausible and stable. It must not include personal details such as the hostname.
func newDevice() (jjvconf.Device, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	lang, region := parseLocale(systemLocale())
	zone := "UTC"
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, z, ok := strings.Cut(p, "zoneinfo/"); ok {
			zone = z
		}
	}
	_, offset := time.Now().Zone()
	model, osName := describeSystem()
	return jjvconf.Device{
		"productId": 10001, "platform": jjvconf.PlatformTag, "channel": jjvconf.ChannelTag,
		"appVer": jjvconf.DefaultAppVer, "lang": lang, "deviceId": hex.EncodeToString(random[:16]),
		"deviceModel": model, "deviceOs": osName,
		"deviceInfoV2": map[string]any{"countryCode": region, "languageCode": lang,
			"timezone": fmt.Sprintf("UTC%+d", offset/3600), "timezoneCountry": zone},
		"fingerprintRawDatas": map[string]any{"keychain": hex.EncodeToString(random[16:]),
			"googleID": "", "gsfID": "", "mediaID": "", "androidID": ""},
		"routerUserGeo": map[string]any{}, "useOtherVpn": false,
	}, nil
}

func systemLocale() string {
	if runtime.GOOS == "darwin" {
		if l := output("defaults", "read", "-g", "AppleLocale"); l != "" {
			return l
		}
	}
	if l := os.Getenv("LC_ALL"); l != "" {
		return l
	}
	return os.Getenv("LANG")
}

// parseLocale splits a locale such as "de_DE.UTF-8" or "zh-Hans_CN" into language and region,
// defaulting to en and US.
func parseLocale(locale string) (lang, region string) {
	lang, region = "en", "US"
	if i := strings.IndexAny(locale, ".@"); i >= 0 {
		locale = locale[:i]
	}
	for i, part := range strings.FieldsFunc(locale, func(r rune) bool { return r == '_' || r == '-' }) {
		if len(part) != 2 {
			continue
		}
		if i == 0 {
			lang = strings.ToLower(part)
		} else {
			region = strings.ToUpper(part)
		}
	}
	return lang, region
}

func describeSystem() (model, osName string) {
	model, osName = "PC", runtime.GOOS
	switch runtime.GOOS {
	case "darwin":
		model = "Mac"
		if m := output("sysctl", "-n", "hw.model"); m != "" {
			model = m
		}
		osName = fmt.Sprintf("Version %s (Build %s)",
			output("sw_vers", "-productVersion"), output("sw_vers", "-buildVersion"))
	case "linux":
		b, _ := os.ReadFile("/etc/os-release")
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				osName = strings.Trim(v, `"`)
			}
		}
	}
	return model, osName
}

func output(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
