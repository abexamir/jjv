package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const releasesURL = "https://github.com/abexamir/jjv/releases"

// cmdUpdate replaces this binary with the newest stable release.
func cmdUpdate(args []string) error {
	flags := flag.NewFlagSet("update", flag.ExitOnError)
	force := flags.Bool("force", false, "replace a development build too")
	_ = flags.Parse(args)

	client, err := httpClient()
	if err != nil {
		return err
	}
	tag, err := latestTag(client, releasesURL)
	if err != nil {
		return err
	}
	current := versionString()
	if current == tag {
		fmt.Printf("jjv %s is the newest release\n", current)
		return nil
	}
	if strings.HasPrefix(current, "dev") && !*force {
		return fmt.Errorf("this is a development build (%s), possibly newer than %s; use `jjv update --force` to replace it", current, tag)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	fmt.Printf("downloading jjv %s\n", tag)
	data, err := fetchRelease(client, releasesURL+"/download/"+tag+"/", assetName())
	if err != nil {
		return err
	}
	if err := replaceBinary(exe, data); err != nil {
		return err
	}
	fmt.Printf("updated %s: %s -> %s%s\n", exe, current, tag, restartHint())
	return nil
}

func assetName() string {
	name := "jjv-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// latestTag reads the newest stable tag from where the "latest" page redirects to.
func latestTag(client *http.Client, releases string) (string, error) {
	resp, err := client.Head(releases + "/latest")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	tag := path.Base(resp.Request.URL.Path)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(tag, "v") {
		return "", fmt.Errorf("could not find the newest release (%s)", resp.Status)
	}
	return tag, nil
}

// fetchRelease downloads a release file and checks it against SHA256SUMS.
func fetchRelease(client *http.Client, base, name string) ([]byte, error) {
	sums, err := get(client, base+"SHA256SUMS")
	if err != nil {
		return nil, err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("the release has no %s", name)
	}
	data, err := get(client, base+name)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
		return nil, fmt.Errorf("%s does not match its checksum; try again", name)
	}
	return data, nil
}

// replaceBinary swaps exe by rename, which leaves a running tunnel alone. Windows can't replace
// a running binary but can move it aside, to exe.old.
func replaceBinary(exe string, data []byte) error {
	tmp := exe + ".new"
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Rename(tmp, exe)
	}
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("the previous version is still running; run `jjv restart` first: %w", err)
	}
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Rename(old, exe)
		return err
	}
	return nil
}
