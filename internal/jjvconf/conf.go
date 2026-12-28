// Package jjvconf holds jjv's filesystem layout and the persisted state it reads and
// writes: config (~/.config/jjv), state (~/.local/state/jjv) and data (~/.local/share/jjv)
// directories, the device identity, the login session, the signed-API crypto keys, the API
// endpoint config, routing settings and saved nodes. Layout matches the Python jjv so the
// two are interchangeable; everything is overridable by environment for portability.
package jjvconf

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// HostOS is the canonical platform tag the JumpJump API expects.
var HostOS = map[string]string{"darwin": "macos", "linux": "linux", "windows": "windows"}[runtime.GOOS]

// Win reports whether we're on Windows (drives the %APPDATA%/%LOCALAPPDATA% layout).
var Win = runtime.GOOS == "windows"

func home() string { h, _ := os.UserHomeDir(); return h }

func join(parts ...string) string { return filepath.Join(parts...) }

// configDir/stateDir/dataDir resolve the three root directories, honouring JJV_* overrides,
// XDG on Linux/macOS and %APPDATA%/%LOCALAPPDATA% on Windows.
var (
	ConfDir  = configDir()
	StateDir = stateDir()
	ShareDir = dataDir()
)

func configDir() string {
	if v := os.Getenv("JJV_CONFIG"); v != "" {
		return v
	}
	if Win {
		return join(envWindows("APPDATA", "AppData", "Roaming"), "jjv")
	}
	return xdg("XDG_CONFIG_HOME", ".config", "jjv")
}

func stateDir() string {
	if v := os.Getenv("JJV_STATE"); v != "" {
		return v
	}
	if Win {
		return join(envWindows("LOCALAPPDATA", "AppData", "Local"), "jjv", "state")
	}
	return xdg("XDG_STATE_HOME", ".local", "state", "jjv")
}

func dataDir() string {
	if v := os.Getenv("JJV_SHARE"); v != "" {
		return v
	}
	if Win {
		return join(envWindows("LOCALAPPDATA", "AppData", "Local"), "jjv")
	}
	return xdg("XDG_DATA_HOME", ".local", "share", "jjv")
}

func xdg(env string, chain ...string) string {
	if v := os.Getenv(env); v != "" {
		return join(v, "jjv")
	}
	return join(append([]string{home()}, chain...)...)
}

func envWindows(env string, chain ...string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return join(append([]string{home()}, chain...)...)
}

// Derived file/directory paths.
var (
	NodesDir     = join(ConfDir, "nodes")
	SettingsFile = join(ConfDir, "config.json")
	DeviceFile   = join(ConfDir, "device.json")
	SessionFile  = join(ConfDir, "session.json")
	CryptoFile   = join(ConfDir, "crypto.json")
	ApiConfFile  = join(ConfDir, "apiconfig.json")

	RunConfFile = join(StateDir, "run.json")
	PIDFile     = join(StateDir, "xray.pid")
	LogFile     = join(StateDir, "xray.log")

	// XrayCoreBin is the patched open-source data plane. The single binary embeds it, so
	// this is only a fallback for an external binary (JJV_XRAY_CORE_BIN or bin/xray-jjv).
	XrayCoreBin = envBin("JJV_XRAY_CORE_BIN", "bin", xrayBin())
	JjvCoreBin  = join(ShareDir, coreBin()) // proprietary masked-core host (fallback path)
	AssetsDir   = assetsDir()
)

func xrayBin() string {
	if Win {
		return "xray-jjv.exe"
	}
	return "xray-jjv"
}
func coreBin() string {
	if Win {
		return "jjv-core.exe"
	}
	return "jjv-core"
}
func assetsDir() string {
	if v := os.Getenv("JJV_ASSETS"); v != "" {
		return v
	}
	return join(ShareDir, "assets")
}

func envBin(env string, chain ...string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return join(append([]string{ShareDir}, chain...)...)
}

// CorePort is where the masked core (or, in fallback mode, xray-jjv) serves its SOCKS.
const CorePort = 15490

// Platform/channel tags the server expects, per platform (overridable).
var (
	PlatformTag = envOr("JJV_PLATFORM", tag("desktop-macos", "desktop-linux", "desktop-windows"))
	ChannelTag  = envOr("JJV_CHANNEL", tag("apple", "official", "official"))
)

func tag(mac, lin, win string) string {
	switch HostOS {
	case "macos":
		return mac
	case "windows":
		return win
	default:
		return lin
	}
}

func envOr(env, def string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return def
}

// ProxyProtocols are the outbound protocols the portable data plane can run.
var ProxyProtocols = []string{"vless", "vmess", "trojan", "shadowsocks"}

// EnvelopeFields are device-identity fields repeated at the API-envelope level for
// header/signing purposes (see AGENTS.md "The CallApiConfig envelope").
var EnvelopeFields = []string{"deviceId", "appVer", "channel", "lang", "platform",
	"productId", "deviceModel", "deviceOs", "fingerprintRawDatas", "routerUserGeo"}

// PayloadFields are the device-identity fields that go inside the request bodyContent.
var PayloadFields = []string{"productId", "platform", "channel", "appVer", "lang",
	"deviceId", "deviceModel", "deviceOs", "deviceInfoV2", "fingerprintRawDatas",
	"routerUserGeo", "useOtherVpn"}

// ---- typed state ----

// Rule is one split-routing entry: send Target to Action (proxy|direct|block).
type Rule struct {
	Action string `json:"action"`
	Target string `json:"target"`
}

// Settings is the user's routing configuration (config.json).
type Settings struct {
	Node    string `json:"node"`
	Listen  string `json:"listen"`
	Port    int    `json:"port"`
	Default string `json:"default"`
	Rules   []Rule `json:"rules"`
}

// DefaultSettings returns the out-of-the-box routing: everything through the proxy.
func DefaultSettings() Settings {
	return Settings{Listen: "127.0.0.1", Port: 1080, Default: "proxy", Rules: []Rule{}}
}

// LoadSettings reads config.json, falling back to defaults for absent keys.
func LoadSettings() Settings {
	s := DefaultSettings()
	if b, err := os.ReadFile(SettingsFile); err == nil {
		_ = json.Unmarshal(b, &s)
		if s.Rules == nil {
			s.Rules = []Rule{}
		}
	}
	return s
}

// SaveSettings writes config.json atomically at 0600.
func SaveSettings(s Settings) error { return WritePrivate(SettingsFile, s) }

// Device is the persisted device identity block (a flexible JSON object).
type Device map[string]any

// LoadDevice reads device.json.
func LoadDevice() (Device, error) {
	b, err := os.ReadFile(DeviceFile)
	if err != nil {
		return nil, err
	}
	var d Device
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	return d, nil
}

// SaveDevice writes device.json at 0600.
func SaveDevice(d Device) error { return WritePrivate(DeviceFile, d) }

// DevicePayload builds the request bodyContent device block: the PAYLOAD_FIELDS present in
// the stored identity, overridden by any extra fields (authorization, routerUserGeo, ...).
func DevicePayload(extra map[string]any) (map[string]any, error) {
	d, err := LoadDevice()
	if err != nil {
		return nil, ErrNoDevice
	}
	p := map[string]any{}
	for _, k := range PayloadFields {
		if v, ok := d[k]; ok {
			p[k] = v
		}
	}
	for k, v := range extra {
		p[k] = v
	}
	return p, nil
}

// ApplyEnvelope adds the ENVELOPE_FIELDS from the device identity to an API envelope.
func ApplyEnvelope(env map[string]any) {
	if d, err := LoadDevice(); err == nil {
		for _, k := range EnvelopeFields {
			if v, ok := d[k]; ok {
				env[k] = v
			}
		}
	}
}

// Session is the saved login result.
type Session struct {
	Authorization     string `json:"authorization"`
	Token             string `json:"token"`
	Username          string `json:"username"`
	AccountID         string `json:"accountId"`
	AccountRole       string `json:"accountRole"`
	MemberLevel       int    `json:"memberLevel"`
	ServiceName       string `json:"serviceName"`
	ServiceExpireTime string `json:"serviceExpireTime"`
}

// SaveSession writes session.json at 0600.
func SaveSession(s Session) error { return WritePrivate(SessionFile, s) }

// LoadSession reads session.json.
func LoadSession() (Session, error) {
	var s Session
	b, err := os.ReadFile(SessionFile)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// HasSession reports whether a login session exists.
func HasSession() bool {
	_, err := os.Stat(SessionFile)
	return err == nil
}

// CryptoKeys are the signed-API body crypto keys (proprietary app secrets, local only).
type CryptoKeys struct {
	ReqKey       string `json:"req_key"`
	RespKey      string `json:"resp_key"`
	CryptoKeyHdr string `json:"crypto_key_hdr"`
}

// LoadCrypto reads crypto.json, letting JJV_* environment variables override each field.
func LoadCrypto() (CryptoKeys, error) {
	var c CryptoKeys
	if b, err := os.ReadFile(CryptoFile); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if v := os.Getenv("JJV_REQ_KEY"); v != "" {
		c.ReqKey = v
	}
	if v := os.Getenv("JJV_RESP_KEY"); v != "" {
		c.RespKey = v
	}
	if v := os.Getenv("JJV_CRYPTO_KEY_HDR"); v != "" {
		c.CryptoKeyHdr = v
	}
	if len(c.ReqKey) != 32 || len(c.RespKey) != 32 || c.CryptoKeyHdr == "" {
		return c, ErrMissingKeys
	}
	return c, nil
}

// ApiConfig holds the API endpoint groups (xapi/xlog/xrouter) + deviceId.
type ApiConfig struct {
	ApiGroupUrls         map[string][]string `json:"apiGroupUrls"`
	FallbackApiGroupUrls map[string][]string `json:"fallbackApiGroupUrls"`
	DeviceID             string              `json:"deviceId"`
}

// LoadApiConf reads apiconfig.json.
func LoadApiConf() (ApiConfig, error) {
	var c ApiConfig
	b, err := os.ReadFile(ApiConfFile)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// Node is a saved server node (nodes/<slug>.json). A portable node carries a plain proxy
// "outbound"; a native/masked node carries Native:true + a "coreOutbound" SOCKS hop.
type Node struct {
	Name         string         `json:"name"`
	Title        string         `json:"title"`
	Country      string         `json:"country"`
	Synced       int64          `json:"synced"`
	Native       bool           `json:"native,omitempty"`
	Outbound     map[string]any `json:"outbound,omitempty"`
	CoreOutbound map[string]any `json:"coreOutbound,omitempty"`
}

// LoadNode reads a saved node by name (defaults to the selected node in settings).
func LoadNode(name string) (Node, error) {
	var n Node
	if name == "" {
		name = LoadSettings().Node
	}
	if name == "" {
		return n, ErrNoNode
	}
	b, err := os.ReadFile(join(NodesDir, Slug(name)+".json"))
	if err != nil {
		return n, err
	}
	return n, json.Unmarshal(b, &n)
}

// SaveNode writes a saved node.
func SaveNode(n Node) error {
	if err := os.MkdirAll(NodesDir, 0o700); err != nil {
		return err
	}
	return WritePrivate(join(NodesDir, Slug(n.Name)+".json"), n)
}

// SelectedNode returns the node named in settings.
func SelectedNode() (Node, error) { return LoadNode("") }

// WritePrivate writes v as indented JSON to path, creating parents at 0700 and the file at
// 0600, atomically (temp file + rename) so a crash never leaves a half-written state file.
func WritePrivate(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Slug normalizes a node/group name into a filesystem-safe key.
func Slug(text string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(text) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "node"
	}
	return s
}

// Sentinel errors callers can distinguish.
var (
	ErrMissingKeys = errors.New("signed-API keys not configured; set ~/.config/jjv/crypto.json " +
		"(req_key/resp_key/crypto_key_hdr) or JJV_REQ_KEY/JJV_RESP_KEY/JJV_CRYPTO_KEY_HDR")
	ErrNoNode   = errors.New("no node selected; run `jjv connect <code>`")
	ErrNoDevice = errors.New("no device identity; run `jjv bootstrap` or import one (`jjv device import`)")
)