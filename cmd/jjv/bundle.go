package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// bundle is a whole setup in one file. Device, session and apiconfig stay raw so fields this
// binary does not model survive the trip.
type bundle struct {
	Version   int             `json:"jjvBundle"`
	Created   int64           `json:"created"`
	Device    json.RawMessage `json:"device"`
	Session   json.RawMessage `json:"session"`
	ApiConfig json.RawMessage `json:"apiconfig"`
	Crypto    json.RawMessage `json:"crypto,omitempty"`
	Nodes     []jjvconf.Node  `json:"nodes"`
	Settings  bundleSettings  `json:"settings"`
}

type bundleSettings struct {
	Node   string `json:"node"`
	Listen string `json:"listen"`
	Port   int    `json:"port"`
}

func cmdBundle(args []string) error {
	flags := flag.NewFlagSet("bundle", flag.ExitOnError)
	tunnelOnly := flags.Bool("tunnel-only", false, "leave out the account session, API config and API keys")
	pos := parseMixed(flags, args)
	if len(pos) == 2 && pos[0] == "export" {
		return exportBundle(pos[1], *tunnelOnly)
	}
	if len(pos) == 2 && pos[0] == "import" {
		return importBundle(pos[1])
	}
	return errors.New("usage: jjv bundle export FILE [--tunnel-only] | import FILE")
}

func exportBundle(path string, tunnelOnly bool) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	b := bundle{Version: 1, Created: time.Now().Unix(), Nodes: []jjvconf.Node{},
		Settings: bundleSettings{s.Node, s.Listen, s.Port}}
	if b.Device, err = readRaw(jjvconf.DeviceFile); err != nil {
		return err
	}
	if b.Device == nil {
		return jjvconf.ErrNoDevice
	}
	if !tunnelOnly {
		if b.Session, err = readRaw(jjvconf.SessionFile); err != nil {
			return err
		}
		if b.ApiConfig, err = readRaw(jjvconf.ApiConfFile); err != nil {
			return err
		}
		if b.Crypto, err = readRaw(jjvconf.CryptoFile); err != nil {
			return err
		}
	}
	files, _ := filepath.Glob(filepath.Join(jjvconf.NodesDir, "*.json"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var n jjvconf.Node
		if err := json.Unmarshal(raw, &n); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		b.Nodes = append(b.Nodes, n)
	}
	out, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(out, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("wrote %s: device + %d node(s). Keep it private: it carries credentials.\n", path, len(b.Nodes))
	return nil
}

func importBundle(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return fmt.Errorf("%s is not a valid bundle: %w", path, err)
	}
	if b.Version == 0 {
		return errors.New("not a jjv bundle (missing jjvBundle marker)")
	}
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	for _, f := range []struct {
		path string
		data json.RawMessage
	}{
		{jjvconf.DeviceFile, b.Device},
		{jjvconf.ApiConfFile, b.ApiConfig},
		{jjvconf.SessionFile, b.Session},
		{jjvconf.CryptoFile, b.Crypto},
	} {
		if len(f.data) == 0 || string(f.data) == "null" {
			continue
		}
		if err := jjvconf.WritePrivate(f.path, f.data); err != nil {
			return err
		}
	}
	// Select the bundle's node if this binary can run it, else the first that it can.
	selected := ""
	runnable := 0
	for _, n := range b.Nodes {
		if err := jjvconf.SaveNode(n); err != nil {
			return err
		}
		if n.Native || n.Outbound == nil {
			continue
		}
		runnable++
		if selected == "" || n.Name == b.Settings.Node {
			selected = n.Name
		}
	}
	if selected != "" {
		s.Node = selected
	}
	if b.Settings.Listen != "" {
		s.Listen = b.Settings.Listen
	}
	if b.Settings.Port != 0 {
		s.Port = b.Settings.Port
	}
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("imported %d node(s), %d runnable here; selected: %s%s\n",
		len(b.Nodes), runnable, orDash(s.Node), restartHint())
	return nil
}

// readRaw reads a JSON state file verbatim; a missing file is nil.
func readRaw(path string) (json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !json.Valid(b) {
		err = fmt.Errorf("%s is not valid JSON", path)
	}
	return b, err
}
