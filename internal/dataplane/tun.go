package dataplane

import (
	"runtime"

	"github.com/xtls/xray-core/infra/conf"
)

const (
	tunAddress = "198.18.0.1/30"
	// tunDNS is where the system sends its DNS queries in TUN mode. Nothing has this address:
	// queries reach the tunnel by route and are answered there.
	tunDNS = "198.18.0.5"
)

// TunSupported reports whether TUN mode works on this system.
var TunSupported = runtime.GOOS == "darwin" || runtime.GOOS == "linux"

// tunInbound captures the whole system's traffic. Routes and addresses belong to the interface,
// so they vanish with the process, even if it crashes.
func tunInbound(sniffing map[string]any) (map[string]any, error) {
	name := "jjv0"
	if runtime.GOOS == "darwin" { // only utunN is allowed
		var err error
		if name, err = conf.GetAvailableTunName(); err != nil {
			return nil, err
		}
	}
	routes := append(defaultRoutes(), dnsRoutes()...)
	return map[string]any{
		"tag": "tun", "protocol": "tun", "sniffing": sniffing,
		"settings": map[string]any{"name": name, "mtu": 1500, "gateway": []string{tunAddress},
			"autoSystemRoutingTable": routes, "autoOutboundsInterface": "auto"},
	}, nil
}
