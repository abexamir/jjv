// Package dataplane runs the JumpJump tunnel on the embedded, patched xray-core: it builds
// the front-proxy config (SOCKS inbound + split-routing rules + the node's proxy outbound)
// and drives xray in-process via core.LoadConfig -> core.New -> Start/Close.
//
// The embedded core is Xray-core v26.9.9 with xray/vmess-jjv.patch applied (raw-UUID vmess
// authid + AEAD key, non-TLS vless/trojan allowed), so the vendor's servers accept it — no
// proprietary masked core needed.
package dataplane

import (
	"bytes"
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

// BuildConfig assembles the xray config for a saved node + routing settings, mirroring the
// Python jjv's build(): SOCKS inbound with sniffing, the node's outbound tagged "proxy"
// (mux stripped — the vendor's h2mux stalls stock xray), plus direct/block outbounds and
// the user's split rules with a private-range fallback to direct.
func BuildConfig(node jjvconf.Node, s jjvconf.Settings) (map[string]any, error) {
	src := node.Outbound
	if node.Native {
		src = node.CoreOutbound
	}
	out, err := cloneMap(src)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("node has no outbound; run `jjv connect <code>` first")
	}
	out["tag"] = "proxy"
	delete(out, "mux")

	var rules []map[string]any
	hasIP := false
	for _, r := range s.Rules {
		kind, m, err := ruleKind(r.Target)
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

	conf := map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []map[string]any{{
			"tag": "socks", "protocol": "socks", "listen": s.Listen, "port": s.Port,
			"settings": map[string]any{"auth": "noauth", "udp": true},
			"sniffing": map[string]any{"enabled": true, "routeOnly": true,
				"destOverride": []string{"http", "tls", "quic"}},
		}},
		"outbounds": outs,
		"routing":   map[string]any{"domainStrategy": "AsIs", "rules": rules},
	}
	if hasIP {
		// IP rules need hostnames resolved; resolve through the tunnel, not local DNS.
		conf["routing"].(map[string]any)["domainStrategy"] = "IPIfNonMatch"
		conf["dns"] = map[string]any{"tag": "dns",
			"servers": []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query", "tcp://8.8.8.8"}}
		conf["routing"].(map[string]any)["rules"] =
			append([]map[string]any{{"inboundTag": []string{"dns"}, "outboundTag": "proxy"}}, rules...)
	}
	return conf, nil
}

// ruleKind classifies a routing target as an xray "ip" or "domain" matcher (ports of the
// Python jjv's rule_kind): geoip:/CIDR are ip; geosite:/full:/keyword:/regexp:/domain: and
// bare domains are domain (bare domains get the explicit domain: prefix, lowercased).
func ruleKind(target string) (string, string, error) {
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
	d := strings.TrimPrefix(target, "*.")
	if !domainRe.MatchString(d) {
		return "", "", fmt.Errorf("not a domain, IP range or geosite:/geoip: matcher: %s", target)
	}
	return "domain", "domain:" + strings.ToLower(d), nil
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

// RunConfig is the daemon body: load the xray config from a JSON file, start the embedded
// core in-process, and block until SIGINT/SIGTERM, then shut it down cleanly. It never
// returns until signalled.
func RunConfig(confPath string) error {
	b, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	// Geo data for user geoip:/geosite: rules, if the user has any on disk.
	if assets := jjvconf.AssetsDir; dirExists(assets) {
		os.Setenv("XRAY_LOCATION_ASSET", assets)
	}
	c, err := core.LoadConfig("json", bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	server, err := core.New(c)
	if err != nil {
		return fmt.Errorf("create server: %w", err)
	}
	if err := server.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	<-sigs
	server.Close()
	return nil
}

// Listening reports whether something is accepting TCP connections on host:port.
func Listening(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), 800*1e6)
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