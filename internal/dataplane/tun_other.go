//go:build !darwin && !linux

package dataplane

import (
	"errors"
	"syscall"
)

var errNoTun = errors.New("TUN mode is not available on this system")

func defaultRoutes() []string { return nil }
func dnsRoutes() []string     { return nil }

func DNSWarning() string { return "" }

func setSystemDNS(string) (func(), error) { return nil, errNoTun }

func PhysicalInterface() (string, error) { return "", errNoTun }

func BindControl(string) (func(network, address string, c syscall.RawConn) error, error) {
	return nil, errNoTun
}
