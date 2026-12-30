package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abexamir/jjv/internal/dataplane"
	"github.com/abexamir/jjv/internal/jjvconf"
)

const geoURL = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/"

// cmdGeo downloads the data behind geoip:/geosite: rules, through the tunnel when it is up.
func cmdGeo(_ []string) error {
	client, err := httpClient()
	if err != nil {
		return err
	}
	return fetchGeo(client, geoURL, jjvconf.AssetsDir)
}

// httpClient is for downloads. It goes through the tunnel when that is up.
func httpClient() (*http.Client, error) {
	client := &http.Client{Timeout: 5 * time.Minute}
	if runningPid() > 0 {
		s, err := jjvconf.LoadSettings()
		if err != nil {
			return nil, err
		}
		proxy := &url.URL{Scheme: "socks5h", Host: hostPort(dataplane.DialHost(s.Listen), s.Port)}
		client.Transport = &http.Transport{Proxy: http.ProxyURL(proxy)}
	}
	return client, nil
}

// fetchGeo installs both files only once both match their published checksums.
func fetchGeo(client *http.Client, base, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	names := []string{"geoip.dat", "geosite.dat"}
	tmp := func(name string) string { return filepath.Join(dir, name+".tmp") }
	for _, name := range names {
		defer os.Remove(tmp(name))
		data, err := get(client, base+name)
		if err != nil {
			return err
		}
		sum, err := get(client, base+name+".sha256sum")
		if err != nil {
			return err
		}
		got := sha256.Sum256(data)
		if want := strings.Fields(string(sum)); len(want) == 0 || want[0] != hex.EncodeToString(got[:]) {
			return fmt.Errorf("%s does not match its checksum; try again", name)
		}
		if err := os.WriteFile(tmp(name), data, 0o600); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err := os.Rename(tmp(name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	fmt.Printf("geo data updated in %s%s\n", dir, restartHint())
	return nil
}

func get(client *http.Client, u string) ([]byte, error) {
	resp, err := client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
