// Package dataplane runs the JumpJump tunnel on the embedded, patched xray-core: it builds
// the front-proxy config (SOCKS inbound + split-routing rules + the node's proxy outbound)
// and drives xray in-process via core.LoadConfig -> core.New -> Start/Close.
//
// The embedded core is Xray-core v26.9.9 with third_party/vmess-jjv.patch applied (raw-UUID vmess
// authid + AEAD key, non-TLS vless/trojan allowed), so the vendor's servers accept it — no
// proprietary masked core needed.
package dataplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/xtls/xray-core/common/log"
	"github.com/xtls/xray-core/core"
	_ "github.com/xtls/xray-core/main/distro/all" // register all protocols/transports + JSON loader

	"github.com/abexamir/jjv/internal/jjvconf"
)

// privateCIDRs stands in for xray's geoip:private rule so the default config needs no
// geoip.dat on disk — the binary stays standalone. Same intent: never proxy private/local
// destinations.
var privateCIDRs = []string{
	"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
	"224.0.0.0/4", "240.0.0.0/4",
	"::/128", "::1/128", "fe80::/10", "fc00::/7",
}

var domainRe = regexp.MustCompile(`^[\w-]+(\.[\w-]+)*$`)

// BuildConfig assembles the xray config for a saved node + routing settings: SOCKS inbound with sniffing, the node's outbound tagged "proxy"
// (mux stripped — the vendor's h2mux stalls stock xray), plus direct/block outbounds and
// the user's split rules with a private-range fallback to direct.
func BuildConfig(node jjvconf.Node, s jjvconf.Settings) (map[string]any, error) {
	if node.Native {
		return nil, fmt.Errorf("'%s' only runs in the official app; "+
			"fetch another with `jjv connect <server>`", node.Name)
	}
	if node.Outbound == nil {
		return nil, errors.New("node has no outbound; run `jjv connect <server>` first")
	}
	out, err := proxyOutbound(node.Outbound)
	if err != nil {
		return nil, err
	}

	var rules []map[string]any
	hasIP := false
	for _, r := range s.Rules {
		kind, m, err := RuleKind(r.Target)
		if err != nil {
			return nil, err
		}
		if kind == "ip" {
			hasIP = true
		}
		m = strings.TrimPrefix(m, "keyword:")
		rules = append(rules, map[string]any{kind: []string{m}, "outboundTag": r.Action})
	}
	rules = append(rules, map[string]any{"ip": privateCIDRs, "outboundTag": "direct"})

	// The first outbound is xray's default; put the configured default first (stable).
	outs := []map[string]any{
		out,
		{"tag": "direct", "protocol": "freedom"},
		{"tag": "block", "protocol": "blackhole"},
	}
	sort.SliceStable(outs, func(i, j int) bool {
		return outs[i]["tag"] == s.Default && outs[j]["tag"] != s.Default
	})

	// Failover candidates, including the first server so that it can be returned to.
	if len(node.Backups) > 0 {
		for i, o := range append([]map[string]any{node.Outbound}, node.Backups...) {
			b, err := proxyOutbound(o)
			if err != nil {
				return nil, err
			}
			b["tag"] = fmt.Sprint(backupPrefix, i)
			outs = append(outs, b)
		}
	}

	sniffing := map[string]any{"enabled": true, "routeOnly": true,
		"destOverride": []string{"http", "tls", "quic"}}
	inbounds := []map[string]any{{
		"tag": "socks", "protocol": "socks", "listen": s.Listen, "port": s.Port,
		"settings": map[string]any{"auth": "noauth", "udp": true},
		"sniffing": sniffing,
	}}
	if s.Tun() {
		tun, err := tunInbound(sniffing)
		if err != nil {
			return nil, err
		}
		inbounds = append(inbounds, tun)
		outs = append(outs, map[string]any{"tag": "dns-out", "protocol": "dns"})
		rules = append([]map[string]any{{"inboundTag": []string{"tun"}, "port": "53", "outboundTag": "dns-out"}}, rules...)
		// The servers may not carry IPv6. Refusing it makes programs use IPv4 at once.
		rules = append(rules, map[string]any{"inboundTag": []string{"tun"}, "ip": []string{"::/0"}, "outboundTag": "block"})
	}

	conf := map[string]any{
		"log":       map[string]any{"loglevel": "warning"},
		"inbounds":  inbounds,
		"outbounds": outs,
		"routing":   map[string]any{"domainStrategy": "AsIs", "rules": rules},
	}
	if hasIP {
		// IP rules need hostnames resolved.
		conf["routing"].(map[string]any)["domainStrategy"] = "IPIfNonMatch"
	}
	if hasIP || s.Tun() {
		// Resolve through the tunnel, not local DNS.
		conf["dns"] = map[string]any{"tag": "dns", "queryStrategy": "UseIPv4",
			"servers": []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query", "tcp://8.8.8.8"}}
		conf["routing"].(map[string]any)["rules"] =
			append([]map[string]any{{"inboundTag": []string{"dns"}, "outboundTag": "proxy"}}, rules...)
	}
	return conf, nil
}

// RuleKind classifies a routing target as an xray "ip" or "domain" matcher : geoip:, CIDRs and bare IPs are ip; geosite:/full:/keyword:/regexp:/domain: and
// bare domains are domain (bare domains get the explicit domain: prefix, lowercased).
func RuleKind(target string) (string, string, error) {
	if strings.HasPrefix(target, "geoip:") {
		return "ip", target, nil
	}
	for _, p := range []string{"geosite:", "full:", "keyword:", "regexp:", "domain:"} {
		if strings.HasPrefix(target, p) {
			return "domain", target, nil
		}
	}
	if _, _, err := net.ParseCIDR(target); err == nil {
		return "ip", target, nil
	}
	if net.ParseIP(target) != nil {
		return "ip", target, nil
	}
	d := strings.TrimPrefix(target, "*.")
	if !domainRe.MatchString(d) {
		return "", "", fmt.Errorf("not a domain, IP range or geosite:/geoip: matcher: %s", target)
	}
	return "domain", "domain:" + strings.ToLower(d), nil
}

// proxyOutbound copies a node outbound, tags it "proxy" and strips mux.
func proxyOutbound(o map[string]any) (map[string]any, error) {
	out, err := cloneMap(o)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("empty outbound")
	}
	out["tag"] = "proxy"
	delete(out, "mux")
	return out, nil
}

func cloneMap(m map[string]any) (map[string]any, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type discardLog struct{}

func (discardLog) Handle(log.Message) {}

// Validate checks that the embedded core accepts conf, including any geo data its rules need.
// It constructs the core, since matchers such as regexps compile only there; no port is
// opened until Start.
func Validate(conf map[string]any) error {
	log.RegisterHandler(discardLog{}) // the daemon logs the same warnings to its own file
	b, err := json.Marshal(conf)
	if err != nil {
		return err
	}
	c, err := loadConfig(b)
	if err != nil {
		return err
	}
	server, err := core.New(c)
	if err != nil {
		return err
	}
	return server.Close()
}

func loadConfig(b []byte) (*core.Config, error) {
	// Geo data for user geoip:/geosite: rules, if the user has any on disk.
	if os.Getenv("XRAY_LOCATION_ASSET") == "" && dirExists(jjvconf.AssetsDir) {
		os.Setenv("XRAY_LOCATION_ASSET", jjvconf.AssetsDir)
	}
	c, err := core.LoadConfig("json", bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return c, nil
}

// RunConfig is the daemon body: load the xray config from a JSON file, start the embedded
// core in-process, call ready, and block until SIGINT/SIGTERM, then shut it down cleanly. A TUN
// daemon also stops when confPath is removed.
func RunConfig(confPath string, ready func()) error {
	b, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	c, err := loadConfig(b)
	if err != nil {
		return err
	}
	server, err := core.New(c)
	if err != nil {
		return fmt.Errorf("create server: %w", err)
	}
	if err := server.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer server.Close()
	tun := tunName(b)
	if tun != "" {
		restore, err := setSystemDNS(tun)
		if err != nil {
			return fmt.Errorf("set DNS: %w", err)
		}
		defer restore()
	}
	_ = os.Remove(jjvconf.FailoverFile)
	ready()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go watch(ctx, server, c)
	if tun == "" {
		<-ctx.Done()
		return nil
	}
	// The user can't signal a root process, but can remove its config.
	for sleep(ctx, 300*time.Millisecond) {
		if _, err := os.Stat(confPath); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	return nil
}

// tunName returns the TUN interface in a run config, if it has one.
func tunName(conf []byte) string {
	var c struct {
		Inbounds []struct {
			Protocol string
			Settings struct{ Name string }
		}
	}
	_ = json.Unmarshal(conf, &c)
	for _, in := range c.Inbounds {
		if in.Protocol == "tun" {
			return in.Settings.Name
		}
	}
	return ""
}

// DialHost maps a listen address to one a local client can connect to.
func DialHost(listen string) string {
	switch listen {
	case "0.0.0.0", "":
		return "127.0.0.1"
	case "::":
		return "::1"
	}
	return listen
}

// Listening reports whether something is accepting TCP connections on listen address host.
func Listening(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(DialHost(host), fmt.Sprint(port)), 800*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
