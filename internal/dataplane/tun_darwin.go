package dataplane

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// defaultRoutes are split by the core into prefixes that outrank the default route. It leaves out
// 0.0.0.0/8, which macOS would take for the default route itself.
func defaultRoutes() []string { return []string{"0.0.0.0/0", "::/0"} }

func dnsRoutes() []string { return nil }

// DNSWarning describes DNS that TUN mode can't capture, if any.
func DNSWarning() string { return "" }

// setSystemDNS points the system's resolver at the tunnel. The entry is temporary: macOS drops
// it when scutil exits, which happens when this process does, however it ends.
func setSystemDNS(string) (restore func(), err error) {
	cmd := exec.Command("/usr/sbin/scutil")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	restore = func() {
		in.Close()
		_ = cmd.Wait()
		flushDNS()
	}
	const key = "State:/Network/Service/jjv/DNS"
	if _, err := io.WriteString(in, "d.init\nd.add ServerAddresses * "+tunDNS+
		"\nd.add SupplementalMatchDomains * \"\"\nadd "+key+" temporary\n"); err != nil {
		restore()
		return nil, err
	}
	for range 50 {
		time.Sleep(50 * time.Millisecond)
		show := exec.Command("/usr/sbin/scutil")
		show.Stdin = strings.NewReader("show " + key + "\n")
		if out, _ := show.Output(); strings.Contains(string(out), tunDNS) {
			flushDNS()
			return restore, nil
		}
	}
	restore()
	return nil, errors.New("macOS did not accept the DNS setting")
}

func flushDNS() {
	_ = exec.Command("/usr/bin/dscacheutil", "-flushcache").Run()
	_ = exec.Command("/usr/bin/killall", "-HUP", "mDNSResponder").Run()
}

// PhysicalInterface is the one behind the default route, ignoring tunnels.
func PhysicalInterface() (string, error) {
	out, err := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet").Output()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "default" && strings.Contains(f[2], "G") && !strings.HasPrefix(f[3], "utun") {
			return f[3], nil
		}
	}
	return "", errors.New("no default route")
}

// BindControl makes a net.Dialer use only the named interface.
func BindControl(name string) (func(network, address string, c syscall.RawConn) error, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return func(network, _ string, c syscall.RawConn) error {
		var bindErr error
		err := c.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				bindErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, iface.Index)
			} else {
				bindErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
			}
		})
		return errors.Join(err, bindErr)
	}, nil
}
