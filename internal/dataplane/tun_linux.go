package dataplane

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// defaultRoutes come in halves, which outrank any default route without replacing it.
func defaultRoutes() []string {
	routes := []string{"0.0.0.0/1", "128.0.0.0/1"}
	if b, err := os.ReadFile("/proc/sys/net/ipv6/conf/all/disable_ipv6"); err == nil && strings.TrimSpace(string(b)) == "0" {
		routes = append(routes, "::/1", "8000::/1")
	}
	return routes
}

func usesResolved() bool {
	_, err := os.Stat("/run/systemd/resolve/resolv.conf")
	if err != nil {
		return false
	}
	_, err = exec.LookPath("resolvectl")
	return err == nil
}

func nameservers() (servers []netip.Addr) {
	b, _ := os.ReadFile("/etc/resolv.conf")
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			if a, err := netip.ParseAddr(f[1]); err == nil {
				servers = append(servers, a.WithZone(""))
			}
		}
	}
	return servers
}

// dnsRoutes sends queries for the system's own DNS servers, often the router, into the tunnel.
func dnsRoutes() (routes []string) {
	if usesResolved() {
		return nil
	}
	for _, a := range nameservers() {
		if a.Is4() && !a.IsLoopback() {
			routes = append(routes, netip.PrefixFrom(a, 32).String())
		}
	}
	return routes
}

// DNSWarning describes DNS that TUN mode can't capture, if any.
func DNSWarning() string {
	if usesResolved() {
		return ""
	}
	for _, a := range nameservers() {
		if a.IsLoopback() {
			return "a local DNS service answers this system's lookups; the ones it sends to your local network bypass the tunnel"
		}
	}
	return ""
}

// setSystemDNS points systemd-resolved at the tunnel. The setting belongs to the interface and
// goes away with it. Without resolved, dnsRoutes does the job.
func setSystemDNS(tun string) (restore func(), err error) {
	if !usesResolved() {
		return func() {}, nil
	}
	for _, args := range [][]string{{"dns", tun, tunDNS}, {"domain", tun, "~."}, {"default-route", tun, "true"}} {
		if out, err := exec.Command("resolvectl", args...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("resolvectl %s: %s", args[0], strings.TrimSpace(string(out)))
		}
	}
	_ = exec.Command("resolvectl", "flush-caches").Run()
	return func() { _ = exec.Command("resolvectl", "revert", tun).Run() }, nil
}

// PhysicalInterface is the one behind the default route with the lowest metric.
func PhysicalInterface() (string, error) {
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return "", err
	}
	name, best := "", 0
	for _, line := range strings.Split(string(b), "\n") {
		// Iface Destination Gateway Flags RefCnt Use Metric Mask ...
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		var metric int
		fmt.Sscan(f[6], &metric)
		if name == "" || metric < best {
			name, best = f[0], metric
		}
	}
	if name == "" {
		return "", errors.New("no default route")
	}
	return name, nil
}

// BindControl makes a net.Dialer use only the named interface.
func BindControl(name string) (func(network, address string, c syscall.RawConn) error, error) {
	return func(_, _ string, c syscall.RawConn) error {
		var bindErr error
		err := c.Control(func(fd uintptr) { bindErr = unix.BindToDevice(int(fd), name) })
		return errors.Join(err, bindErr)
	}, nil
}
