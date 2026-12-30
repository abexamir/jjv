// Package jjvconf holds jjv's filesystem layout and the persisted state it reads and
// writes: config (~/.config/jjv), state (~/.local/state/jjv) and data (~/.local/share/jjv)
// directories, the device identity, the login session, the signed-API crypto keys, the API
// endpoint config, routing settings and saved nodes. Everything is overridable by
// environment for portability.
package jjvconf

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
	// FailoverFile exists while the tunnel runs on a backup server.
	FailoverFile = join(StateDir, "failover.json")

	AssetsDir = assetsDir()
)

func assetsDir() string {
	if v := os.Getenv("JJV_ASSETS"); v != "" {
		return v
	}
	return join(ShareDir, "assets")
}

// CorePort is the local SOCKS port named in getNodesV2 requests; nothing listens on it.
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

// ProxyProtocols are the outbound protocols the embedded xray can run.
var ProxyProtocols = []string{"vless", "vmess", "trojan", "shadowsocks"}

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
	Mode    string `json:"mode,omitempty"`
}

// The two modes: a local proxy, or a network interface that takes the whole system's traffic.
const (
	ModeProxy = "proxy"
	ModeTun   = "tun"
)

// Tun reports whether TUN mode is selected.
func (s Settings) Tun() bool { return s.Mode == ModeTun }

// DefaultSettings returns the out-of-the-box routing: everything through the proxy.
func DefaultSettings() Settings {
	return Settings{Listen: "127.0.0.1", Port: 1080, Default: "proxy", Rules: []Rule{}}
}

// LoadSettings reads config.json, falling back to defaults for absent keys. An unreadable
// or malformed file is an error, so a later save never overwrites the user's rules.
func LoadSettings() (Settings, error) {
	s := DefaultSettings()
	b, err := os.ReadFile(SettingsFile)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s is not valid: %w", SettingsFile, err)
	}
	if s.Rules == nil {
		s.Rules = []Rule{}
	}
	return s, nil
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
	p["appVer"] = appVer(d["appVer"])
	for k, v := range extra {
		p[k] = v
	}
	return p, nil
}

// DefaultAppVer is the app version reported to the server, which refuses old ones (43004).
// JJV_APP_VER overrides it.
const DefaultAppVer = 365

// appVer is JJV_APP_VER, else the newer of the stored version and DefaultAppVer.
func appVer(stored any) int {
	if n, err := strconv.Atoi(os.Getenv("JJV_APP_VER")); err == nil && n > 0 {
		return n
	}
	if n, ok := stored.(float64); ok && int(n) > DefaultAppVer {
		return int(n)
	}
	return DefaultAppVer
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

// Valid reports whether the keys have the right shape.
func (c CryptoKeys) Valid() bool {
	return len(c.ReqKey) == 32 && len(c.RespKey) == 32 && c.CryptoKeyHdr != ""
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
	if !c.Valid() {
		return c, ErrMissingKeys
	}
	return c, nil
}

//go:embed endpoints.json
var builtinEndpoints []byte

// ApiConfig holds the API endpoint groups: xapi (login/data) and xrouter (getNodesV2).
type ApiConfig struct {
	ApiGroupUrls         map[string][]string `json:"apiGroupUrls"`
	FallbackApiGroupUrls map[string][]string `json:"fallbackApiGroupUrls"`
}

// LoadApiConf returns the endpoints from the optional apiconfig.json, followed by the
// built-in ones as fallbacks.
func LoadApiConf() (ApiConfig, error) {
	var c ApiConfig
	b, err := os.ReadFile(ApiConfFile)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, fmt.Errorf("%s is not usable: %w", ApiConfFile, err)
	}
	var builtin map[string][]string
	if err := json.Unmarshal(builtinEndpoints, &builtin); err != nil {
		return c, err
	}
	if c.FallbackApiGroupUrls == nil {
		c.FallbackApiGroupUrls = map[string][]string{}
	}
	for group, urls := range builtin {
		c.FallbackApiGroupUrls[group] = append(c.FallbackApiGroupUrls[group], urls...)
	}
	return c, nil
}

// Node is a saved server node (nodes/<slug>.json). Native marks a node that only the
// official app's core can run; this binary refuses it.
type Node struct {
	Name     string         `json:"name"`
	Title    string         `json:"title"`
	Country  string         `json:"country"`
	Synced   int64          `json:"synced"`
	Native   bool           `json:"native,omitempty"`
	Outbound map[string]any `json:"outbound,omitempty"`
	// Backups are more servers of the same group, for failover.
	Backups []map[string]any `json:"backups,omitempty"`
}

// Failover records which of a node's servers the tunnel moved to, counting from 1.
type Failover struct {
	Server int   `json:"server"`
	Of     int   `json:"of"`
	Since  int64 `json:"since"`
}

// LoadFailover reports the current failover, if there is one.
func LoadFailover() (Failover, bool) {
	var f Failover
	b, err := os.ReadFile(FailoverFile)
	return f, err == nil && json.Unmarshal(b, &f) == nil && f.Server > 1
}

// LoadNode reads a saved node by name (defaults to the selected node in settings).
func LoadNode(name string) (Node, error) {
	var n Node
	if name == "" {
		s, err := LoadSettings()
		if err != nil {
			return n, err
		}
		name = s.Node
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
	GiveBack(tmp)
	return os.Rename(tmp, path)
}

// GiveBack hands a file made by root under sudo to the user who ran sudo.
func GiveBack(path string) {
	uid, err1 := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, err2 := strconv.Atoi(os.Getenv("SUDO_GID"))
	if os.Geteuid() == 0 && err1 == nil && err2 == nil {
		_ = os.Lchown(path, uid, gid)
	}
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
	ErrMissingKeys = errors.New("API keys not configured; run `jjv login` in a terminal to enter them, or set crypto.json " +
		"(req_key/resp_key/crypto_key_hdr) or JJV_REQ_KEY/JJV_RESP_KEY/JJV_CRYPTO_KEY_HDR")
	ErrNoNode   = errors.New("no node selected; run `jjv connect <code>`")
	ErrNoDevice = errors.New("no device identity; run `jjv login`")
)
